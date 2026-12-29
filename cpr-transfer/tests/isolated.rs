//! Disposable CA, loopback only, in-process origin. No deployment settings.
use bytes::Bytes;
use futures_util::{SinkExt, StreamExt};
use http_body_util::{BodyExt, Full};
use hyper::{
    HeaderMap, Request, Response,
    body::Incoming,
    client::conn::http2::{self, SendRequest},
    server::conn::http1,
    service::service_fn,
};
use hyper_util::rt::{TokioExecutor, TokioIo};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::{
    fs, io,
    net::SocketAddr,
    os::unix::fs::DirBuilderExt,
    path::PathBuf,
    process::{Child, Command, Stdio},
    sync::{
        Arc,
        atomic::{AtomicUsize, Ordering::SeqCst},
    },
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::{
    net::{TcpListener, TcpStream},
    sync::Barrier,
    time::{sleep, timeout},
};
use tokio_rustls::{
    TlsConnector,
    client::TlsStream,
    rustls::{
        ClientConfig, RootCertStore,
        pki_types::{CertificateDer, PrivateKeyDer, pem::PemObject},
    },
};
use tokio_tungstenite::{
    accept_async, client_async,
    tungstenite::{Message, client::IntoClientRequest},
};

type Sender = SendRequest<Full<Bytes>>;
const HOST: &str = "transfer.test";
const AUTH: &str = "Bearer synthetic";
const POST: &str = "https://transfer.test/transfer/v1/responses";

struct Lab {
    home: PathBuf,
    address: SocketAddr,
    child: Option<Child>,
}

impl Drop for Lab {
    fn drop(&mut self) {
        if let Some(child) = &mut self.child {
            let _ = child.kill();
            let _ = child.wait();
        }
        let _ = fs::remove_dir_all(&self.home);
    }
}

impl Lab {
    fn prepare(origin: SocketAddr) -> Self {
        let mut id = [0; 16];
        getrandom::fill(&mut id).unwrap();
        let home = std::env::temp_dir().join(format!("cprt-{}", hex::encode(id)));
        fs::DirBuilder::new().mode(0o700).create(&home).unwrap();
        let reservation = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let address = reservation.local_addr().unwrap();
        let lab = Self {
            home,
            address,
            child: None,
        };
        let openssl = |args: &[&str]| {
            assert!(
                Command::new("openssl")
                    .current_dir(&lab.home)
                    .args(args)
                    .stdout(Stdio::null())
                    .stderr(Stdio::null())
                    .status()
                    .unwrap()
                    .success()
            );
        };
        openssl(&[
            "req",
            "-new",
            "-x509",
            "-newkey",
            "ec",
            "-pkeyopt",
            "ec_paramgen_curve:P-256",
            "-nodes",
            "-subj",
            "/CN=Synthetic CA",
            "-days",
            "1",
            "-keyout",
            "ca.key",
            "-out",
            "ca.pem",
            "-addext",
            "basicConstraints=critical,CA:TRUE",
        ]);
        for (i, name) in ["server", "client", "other"].iter().enumerate() {
            openssl(&[
                "req",
                "-new",
                "-newkey",
                "ec",
                "-pkeyopt",
                "ec_paramgen_curve:P-256",
                "-nodes",
                "-subj",
                &format!("/CN={name}"),
                "-keyout",
                &format!("{name}.key"),
                "-out",
                "leaf.csr",
            ]);
            let purpose = if i == 0 { "serverAuth" } else { "clientAuth" };
            fs::write(lab.home.join("ext"), format!("basicConstraints=CA:FALSE\nsubjectAltName=DNS:{HOST}\nextendedKeyUsage={purpose}\n")).unwrap();
            openssl(&[
                "x509",
                "-req",
                "-in",
                "leaf.csr",
                "-CA",
                "ca.pem",
                "-CAkey",
                "ca.key",
                "-set_serial",
                &(i + 1).to_string(),
                "-days",
                "1",
                "-extfile",
                "ext",
                "-out",
                &format!("{name}.pem"),
            ]);
        }
        let cfg = json!({
            "listen":address,
            "origin":format!("http://{origin}"),
            "origin_host":"origin.test",
            "transfer_host":HOST,
            "client_ca":"ca.pem",
            "server_cert":"server.pem",
            "server_key":"server.key",
            "allowed_peer_cert":"client.pem",
            "max_raw_mib":32,
            "snapshot_bytes":64,
            "multi_copy":true,
            "chat":true,
            "private_ws":true
        });
        fs::write(lab.home.join("config.json"), cfg.to_string()).unwrap();
        lab
    }

    async fn start(&mut self) {
        if let Some(mut process) = self.child.take() {
            process.kill().unwrap();
            process.wait().unwrap();
        }
        let runtime = self.home.join("new-api-cpr");
        fs::create_dir_all(&runtime).unwrap();
        self.child = Some(
            Command::new(env!("CARGO_BIN_EXE_cpr-transfer"))
                .env("RUNTIME_DIRECTORY", &runtime)
                .current_dir(&self.home)
                .args(["--config", "config.json"])
                .spawn()
                .unwrap(),
        );
        timeout(Duration::from_secs(5), async {
            loop {
                if TcpStream::connect(self.address).await.is_ok() {
                    let pid = self.child.as_ref().unwrap().id().to_string();
                    let sample = fs::read_to_string(runtime.join("status")).unwrap_or_default();
                    if let Some((writer, data)) = sample.split_once(' ')
                        && writer == pid
                    {
                        let legacy: Value = serde_json::from_str(data).unwrap();
                        assert_eq!(legacy.as_object().unwrap().len(), 13);
                        let current = fs::read_to_string(runtime.join("status-v2")).unwrap();
                        let (writer, data) = current.split_once(' ').unwrap();
                        assert_eq!(writer, pid);
                        let metrics: Value = serde_json::from_str(data).unwrap();
                        for (name, value) in legacy.as_object().unwrap() {
                            assert_eq!(&metrics[name.as_str()], value);
                        }
                        assert_eq!(metrics["origin_posts"], 0);
                        assert_eq!(metrics["active_ws"], 0);
                        assert_eq!(metrics.as_object().unwrap().len(), 15);
                        for name in [
                            "cache_hits",
                            "delta_transfers",
                            "full_transfers",
                            "saved_bytes",
                            "raw_bytes",
                            "wire_bytes",
                        ] {
                            assert_eq!(metrics[name], 0);
                        }
                        break;
                    }
                }
                assert!(self.child.as_mut().unwrap().try_wait().unwrap().is_none());
                sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .unwrap();
    }

    async fn tls(&self, name: &str, alpn: &[u8]) -> anyhow::Result<TlsStream<TcpStream>> {
        let mut roots = RootCertStore::empty();
        roots.add(CertificateDer::from_pem_file(self.home.join("ca.pem"))?)?;
        let provider = Arc::new(tokio_rustls::rustls::crypto::ring::default_provider());
        let mut cfg = ClientConfig::builder_with_provider(provider)
            .with_protocol_versions(&[&tokio_rustls::rustls::version::TLS13])?
            .with_root_certificates(roots)
            .with_client_auth_cert(
                vec![CertificateDer::from_pem_file(
                    self.home.join(format!("{name}.pem")),
                )?],
                PrivateKeyDer::from_pem_file(self.home.join(format!("{name}.key")))?,
            )?;
        cfg.alpn_protocols.push(alpn.to_owned());
        let stream = TcpStream::connect(self.address).await?;
        Ok(TlsConnector::from(Arc::new(cfg))
            .connect(HOST.try_into()?, stream)
            .await?)
    }

    async fn sender(&self, name: &str) -> anyhow::Result<Sender> {
        let tls = self.tls(name, b"h2").await?;
        let (client, conn) = http2::handshake(TokioExecutor::new(), TokioIo::new(tls)).await?;
        tokio::spawn(async move {
            let _ = conn.await;
        });
        Ok(client)
    }
}

fn packet(key: &str, epoch: &[u8], tx: u8, expires: u64) -> Vec<u8> {
    let vectors: Value = serde_json::from_str(include_str!("vectors.json")).unwrap();
    let mut data = hex::decode(vectors[key].as_str().unwrap()).unwrap();
    data[8..24].copy_from_slice(epoch);
    data[24..40].fill(tx);
    data[88..96].copy_from_slice(&expires.to_be_bytes());
    data
}

fn post(data: Vec<u8>, effect: &str) -> Request<Full<Bytes>> {
    Request::post(POST)
        .header("content-type", "application/vnd.newapi.cpr-transfer.v1")
        .header("x-cprt-origin-content-type", "application/json")
        .header("accept-encoding", "identity")
        .header("authorization", AUTH)
        .header("content-length", data.len())
        .header("x-test-effect", effect)
        .body(Full::new(data.into()))
        .unwrap()
}

fn get(path: &str) -> Request<Full<Bytes>> {
    Request::get(format!("https://{HOST}{path}"))
        .body(Full::new(Bytes::new()))
        .unwrap()
}

async fn query(client: &mut Sender, req: Request<Full<Bytes>>) -> (u16, HeaderMap, Bytes) {
    client.ready().await.unwrap();
    let response = client.send_request(req).await.unwrap();
    let (parts, body) = response.into_parts();
    (
        parts.status.as_u16(),
        parts.headers,
        body.collect().await.unwrap().to_bytes(),
    )
}

async fn epoch(client: &mut Sender) -> Vec<u8> {
    let (status, _, bytes) = query(client, get("/transfer/v1/capabilities")).await;
    assert_eq!(status, 200);
    let capabilities: Value = serde_json::from_slice(&bytes).unwrap();
    assert_eq!(capabilities["max_raw_bytes"], 32 << 20);
    assert_eq!(capabilities["max_frame_bytes"], (32 << 20) + 148);
    assert_eq!(capabilities["max_zstd_bytes"], 16 << 20);
    assert_eq!(capabilities["transport"]["max_raw_mib"], 32);
    hex::decode(capabilities["epoch"].as_str().unwrap()).unwrap()
}

async fn mock(
    req: Request<Incoming>,
    calls: Arc<AtomicUsize>,
) -> io::Result<Response<Full<Bytes>>> {
    calls.fetch_add(1, SeqCst);
    let (parts, body) = req.into_parts();
    assert_eq!(parts.uri.path(), "/v1/responses");
    assert_eq!(parts.headers["host"], "origin.test");
    assert_eq!(parts.headers["content-type"], "application/json");
    assert_eq!(parts.headers["authorization"], AUTH);
    assert!(
        !parts
            .headers
            .keys()
            .any(|name| name.as_str().starts_with("x-cprt-"))
    );
    let raw = body.collect().await.unwrap().to_bytes();
    let status = match parts.headers["x-test-effect"].to_str().unwrap() {
        "drop" => return Err(io::Error::other("synthetic close")),
        "reject" => 409,
        _ => 200,
    };
    Ok(Response::builder()
        .status(status)
        .header("x-cprt-result", "miss_not_sent")
        .header("x-cprt-base", "invalid")
        .header("x-gateway-request-id", "synthetic-id")
        .body(Full::new(raw))
        .unwrap())
}

#[tokio::test]
async fn isolated_h2_and_ws() {
    timeout(Duration::from_secs(45), exercise()).await.unwrap();
    timeout(Duration::from_secs(20), interrupted_origin())
        .await
        .unwrap();
}

async fn exercise() {
    let origin = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut lab = Lab::prepare(origin.local_addr().unwrap());
    lab.start().await;
    let calls = Arc::new(AtomicUsize::new(0));
    let counter = calls.clone();
    let server = tokio::spawn(async move {
        loop {
            let (tcp, _) = origin.accept().await.unwrap();
            let counter = counter.clone();
            tokio::spawn(async move {
                let svc = service_fn(move |req| mock(req, counter.clone()));
                let _ = http1::Builder::new()
                    .serve_connection(TokioIo::new(tcp), svc)
                    .await;
            });
        }
    });
    if let Ok(mut denied) = lab.sender("other").await {
        assert!(denied.send_request(get("/readyz")).await.is_err());
    }
    let mut client = lab.sender("client").await.unwrap();
    let first_epoch = epoch(&mut client).await;
    let expires = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap()
        .as_millis() as u64
        + 60000;
    let frame = |key, id| packet(key, &first_epoch, id, expires);
    let vectors: Value = serde_json::from_str(include_str!("vectors.json")).unwrap();
    let first = vectors["first"].as_str().unwrap().as_bytes();
    let next = vectors["next"].as_str().unwrap().as_bytes();

    let mut bad = frame("full_hex", 1);
    bad[116] ^= 1;
    assert_eq!(query(&mut client, post(bad, "ok")).await.0, 400);
    let mut wrong = post(frame("full_hex", 2), "ok");
    *wrong.uri_mut() = "https://wrong.test/transfer/v1/responses".parse().unwrap();
    assert_eq!(query(&mut client, wrong).await.0, 400);
    for header in [
        "authorization",
        "x-cprt-epoch",
        "x-cprt-origin-content-type",
    ] {
        let mut invalid = post(frame("full_hex", 11), "ok");
        invalid.headers_mut().append(header, AUTH.parse().unwrap());
        assert_eq!(query(&mut client, invalid).await.0, 400);
    }
    let mut expired = frame("full_hex", 12);
    expired[88..96].fill(0);
    assert_eq!(query(&mut client, post(expired, "ok")).await.0, 400);
    assert_eq!(calls.load(SeqCst), 0);
    let mut private = frame("full_hex", 3);
    private[4] = 2;
    let (status, h, raw) = query(&mut client, post(private, "ok")).await;
    assert_eq!(status, 200);
    assert_eq!(raw, first);
    assert!(!h.contains_key("x-cprt-snapshot"));
    let metrics: Value =
        serde_json::from_slice(&query(&mut client, get("/metrics")).await.2).unwrap();
    assert_eq!(metrics["snapshots"], 0);
    assert_eq!(metrics["raw_bytes"], first.len());
    assert_eq!(metrics["wire_bytes"], first.len() + 148);

    let (status, h, raw) = query(&mut client, post(frame("full_hex", 4), "ok")).await;
    assert_eq!(status, 200);
    assert_eq!(raw, first);
    assert_eq!(h["x-cprt-result"], "origin");
    assert!(!h.contains_key("x-cprt-base"));
    let base = hex::decode(h["x-cprt-snapshot"].as_bytes()).unwrap();
    let mut delta = frame("delta_hex", 5);
    delta[72..88].copy_from_slice(&base);
    let mut mismatch = delta.clone();
    mismatch[24] += 1;
    mismatch[40] += 1;
    assert_eq!(query(&mut client, post(mismatch, "ok")).await.0, 403);
    let mut altered = delta.clone();
    altered[24..40].fill(13);
    let mut wrong_key = post(altered, "ok");
    wrong_key
        .headers_mut()
        .insert("authorization", "Bearer alternate".parse().unwrap());
    assert_eq!(query(&mut client, wrong_key).await.0, 403);
    assert_eq!(query(&mut client, post(delta.clone(), "ok")).await.2, next);
    assert_eq!(query(&mut client, post(delta.clone(), "ok")).await.0, 409);
    // 64 bytes cannot hold both bodies. Referencing the evicted base now
    // authorizes exactly one recovery with the original header binding.
    delta[24..40].fill(6);
    let (status, h, raw) = query(&mut client, post(delta, "ok")).await;
    assert_eq!(status, 409);
    assert_eq!(h["x-cprt-result"], "miss_not_sent");
    assert!(raw.is_empty());
    assert_eq!(
        query(&mut client, post(frame("recovery_hex", 6), "drop"))
            .await
            .0,
        409
    );
    assert_eq!(calls.load(SeqCst), 3);
    let mut other = lab.sender("client").await.unwrap();
    let recovery = frame("recovery_hex", 6);
    let (a, b) = tokio::join!(
        query(&mut client, post(recovery.clone(), "ok")),
        query(&mut other, post(recovery, "ok"))
    );
    let (winner, loser) = if a.0 == 200 { (a, b) } else { (b, a) };
    assert_eq!(winner.0, 200);
    assert_eq!(winner.1["x-cprt-result"], "origin");
    assert_eq!(winner.2, next);
    assert_eq!(loser.0, 409);
    assert_eq!(loser.1["x-cprt-result"], "rejected");
    assert_eq!(loser.1["x-cprt-code"], "duplicate_tx");
    assert!(loser.2.is_empty());
    assert_eq!(calls.load(SeqCst), 4);

    let (status, h, _) = query(&mut client, post(frame("full_hex", 7), "reject")).await;
    assert_eq!(status, 409);
    assert_eq!(h["x-cprt-result"], "origin");
    let (status, h, _) = query(&mut client, post(frame("full_hex", 8), "drop")).await;
    assert_eq!(status, 502);
    assert_eq!(h["x-cprt-result"], "unknown");
    assert_eq!(
        query(&mut client, post(frame("full_hex", 8), "ok")).await.0,
        409
    );
    assert_eq!(calls.load(SeqCst), 6);
    let duplicate = frame("full_hex", 14);
    let (a, b) = tokio::join!(
        query(&mut client, post(duplicate.clone(), "ok")),
        query(&mut other, post(duplicate, "ok"))
    );
    let mut statuses = [a.0, b.0];
    statuses.sort();
    assert_eq!(statuses, [200, 409]);
    assert_eq!(calls.load(SeqCst), 7);
    lab.start().await;
    let mut new_client = lab.sender("client").await.unwrap();
    let new_epoch = epoch(&mut new_client).await;
    assert_ne!(new_epoch, first_epoch);
    assert_eq!(
        query(&mut new_client, post(frame("full_hex", 9), "ok"))
            .await
            .0,
        409
    );
    assert_eq!(calls.load(SeqCst), 7);
    // H2 DATA boundaries are independent of the 148-byte CPR1 header.
    let mut split = packet("full_hex", &new_epoch, 15, expires);
    split[4] = 2;
    let (parts, _) = post(split.clone(), "ok").into_parts();
    let bytes = split
        .into_iter()
        .map(|b| Ok::<_, io::Error>(hyper::body::Frame::data(Bytes::from(vec![b]))));
    let req = Request::from_parts(
        parts,
        http_body_util::StreamBody::new(futures_util::stream::iter(bytes)),
    );
    let tls = lab.tls("client", b"h2").await.unwrap();
    let (mut chunks, conn) = http2::handshake(TokioExecutor::new(), TokioIo::new(tls))
        .await
        .unwrap();
    let task = tokio::spawn(conn);
    let received = chunks.send_request(req).await.unwrap();
    assert_eq!(
        received.into_body().collect().await.unwrap().to_bytes(),
        first
    );
    assert_eq!(calls.load(SeqCst), 8);
    task.abort();
    server.abort();
    let _ = server.await;
    drop(lab);

    let ws_origin = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut ws_lab = Lab::prepare(ws_origin.local_addr().unwrap());
    ws_lab.start().await;
    // Every rejected handshake must fail before the mock sees a connection.
    for header in [None, Some("origin"), Some("x-cprt-epoch")] {
        let mut request = format!("wss://{HOST}/transfer/v1/ws")
            .into_client_request()
            .unwrap();
        if let Some(name) = header {
            request
                .headers_mut()
                .insert("authorization", AUTH.parse().unwrap());
            request
                .headers_mut()
                .insert(name, "untrusted".parse().unwrap());
        }
        let tls = ws_lab.tls("client", b"http/1.1").await.unwrap();
        assert!(matches!(client_async(request, tls).await,
            Err(tokio_tungstenite::tungstenite::Error::Http(r)) if r.status() == 403));
    }
    let ws_origin = Arc::new(ws_origin);
    let listener = ws_origin.clone();
    let echo = tokio::spawn(async move {
        let (tcp, _) = listener.accept().await.unwrap();
        let mut socket = accept_async(tcp).await.unwrap();
        for _ in 0..5 {
            let incoming = socket.next().await.unwrap().unwrap();
            assert!(incoming.is_text());
            socket.send(incoming).await.unwrap();
        }
    });
    let mut health = ws_lab.sender("client").await.unwrap();
    let ws_epoch = epoch(&mut health).await;
    let tls = ws_lab.tls("client", b"http/1.1").await.unwrap();
    let mut req = format!("wss://{HOST}/transfer/v1/ws")
        .into_client_request()
        .unwrap();
    req.headers_mut()
        .insert("authorization", AUTH.parse().unwrap());
    let (mut socket, _) = client_async(req.clone(), tls).await.unwrap();

    let extra = ws_origin.clone();
    let second = tokio::spawn(async move {
        for _ in 0..2 {
            let (tcp, _) = extra.accept().await.unwrap();
            let mut native = accept_async(tcp).await.unwrap();
            let msg = native.next().await.unwrap().unwrap();
            native.send(msg).await.unwrap();
            let _ = native.next().await;
        }
    });
    let tls = ws_lab.tls("client", b"http/1.1").await.unwrap();
    let (mut idle, _) = client_async(req.clone(), tls).await.unwrap();
    for authorized in [false, true] {
        let mut request = req.clone();
        if !authorized {
            request.headers_mut().remove("authorization");
        }
        let tls = ws_lab.tls("client", b"http/1.1").await.unwrap();
        let Err(tokio_tungstenite::tungstenite::Error::Http(reply)) =
            client_async(request, tls).await
        else {
            panic!("full gateway must send an HTTP response")
        };
        if authorized {
            assert_eq!(reply.status(), 503);
            assert_eq!(reply.headers()["x-cprt-code"], "ws_session_busy");
            assert_eq!(reply.headers()["x-cprt-result"], "rejected");
        } else {
            assert_eq!(reply.status(), 403);
            assert!(!reply.headers().contains_key("x-cprt-code"));
        }
    }
    for i in 0..2 {
        idle.send(Message::Text("alive".into())).await.unwrap();
        assert_eq!(
            idle.next().await.unwrap().unwrap().to_text().unwrap(),
            "alive"
        );
        idle.close(None).await.unwrap();
        loop {
            let m: Value =
                serde_json::from_slice(&query(&mut health, get("/metrics")).await.2).unwrap();
            assert_eq!(m["ws_session_busy"], 1);
            assert_eq!(m["peak_ws"], 2);
            assert_eq!(m["ws_handshake_failures"], 4);
            if m["active_ws"] == 1 {
                break;
            }
            sleep(Duration::from_millis(5)).await;
        }
        if i == 0 {
            let tls = ws_lab.tls("client", b"http/1.1").await.unwrap();
            idle = client_async(req.clone(), tls).await.unwrap().0;
        }
    }
    second.await.unwrap();

    // Keep both HTTP uploads waiting for origin headers while the already
    // established WSS connection delivers a create. Release only after echo.
    let barrier = Arc::new(Barrier::new(3));
    let mut pending = Vec::new();
    for id in [16, 17] {
        let mut sender = health.clone();
        let req = post(packet("full_hex", &ws_epoch, id, expires), "ok");
        let response = tokio::spawn(async move { query(&mut sender, req).await });
        let (tcp, _) = ws_origin.accept().await.unwrap();
        let gate = barrier.clone();
        pending.push(tokio::spawn(async move {
            let svc = service_fn(move |req| {
                let gate = gate.clone();
                async move {
                    let reply = mock(req, Arc::new(AtomicUsize::new(0))).await?;
                    gate.wait().await;
                    gate.wait().await;
                    Ok::<_, io::Error>(reply)
                }
            });
            http1::Builder::new()
                .keep_alive(false)
                .serve_connection(TokioIo::new(tcp), svc)
                .await
                .unwrap();
            response.await.unwrap()
        }));
    }
    barrier.wait().await;
    let metrics: Value =
        serde_json::from_slice(&query(&mut health, get("/metrics")).await.2).unwrap();
    assert_eq!(metrics["active_uploads"], 2);
    let (status, headers, empty) = query(
        &mut health,
        post(packet("full_hex", &ws_epoch, 18, expires), "ok"),
    )
    .await;
    assert_eq!(status, 503);
    assert_eq!(headers["x-cprt-code"], "remote_upload_busy");
    assert_eq!(headers["x-cprt-result"], "rejected");
    assert!(empty.is_empty());
    assert_eq!(metrics["active_ws"], 1);
    let create = br#"{"type":"response.create","model":"demo","input":"ping"}"#;
    let mut binary = packet("full_hex", &ws_epoch, 10, expires);
    binary[4] = 2;
    let size = (create.len() as u32).to_be_bytes();
    binary[96..100].copy_from_slice(&size);
    binary[112..116].copy_from_slice(&size);
    binary[116..148].copy_from_slice(&Sha256::digest(create));
    binary.truncate(148);
    binary.extend_from_slice(create);
    socket.send(Message::Binary(binary.into())).await.unwrap();
    let echoed = socket.next().await.unwrap().unwrap().into_data();
    assert_eq!(echoed.as_ref(), create);
    barrier.wait().await;
    for task in pending {
        let (status, _, body) = task.await.unwrap();
        assert_eq!(status, 200);
        assert_eq!(body, first);
    }
    // A private receipt precedes the echoed native event. The 64-byte
    // cache evicts the first snapshot when the next create is restored.
    let full = packet("full_hex", &ws_epoch, 21, expires);
    socket.send(Message::Binary(full.into())).await.unwrap();
    let Message::Pong(ack) = socket.next().await.unwrap().unwrap() else {
        panic!("missing private receipt");
    };
    assert_eq!(&ack[..4], b"CPA1");
    assert_eq!(&ack[4..20], &[21; 16]);
    assert_ne!(&ack[20..36], &[0; 16]);
    assert_eq!(socket.next().await.unwrap().unwrap().into_data(), first);

    let mut delta = packet("delta_hex", &ws_epoch, 22, expires);
    delta[72..88].copy_from_slice(&ack[20..36]);
    socket
        .send(Message::Binary(delta.clone().into()))
        .await
        .unwrap();
    let Message::Pong(ack2) = socket.next().await.unwrap().unwrap() else {
        panic!("missing delta receipt")
    };
    assert_eq!(&ack2[..4], b"CPA1");
    assert_eq!(socket.next().await.unwrap().unwrap().into_data(), next);
    delta[24..40].fill(23);
    let delta_size = delta.len();
    socket.send(Message::Binary(delta.into())).await.unwrap();
    let Message::Pong(miss) = socket.next().await.unwrap().unwrap() else {
        panic!("missing miss receipt")
    };
    assert_eq!(&miss[..4], b"CPM1");
    assert_eq!(&miss[4..20], &[23; 16]);
    assert_eq!(&miss[20..36], &ack[20..36]);
    let refill = packet("recovery_hex", &ws_epoch, 23, expires);
    socket.send(Message::Binary(refill.into())).await.unwrap();
    let Message::Pong(restored) = socket.next().await.unwrap().unwrap() else {
        panic!("missing recovery receipt")
    };
    assert_eq!(&restored[..4], b"CPA1");
    assert_eq!(socket.next().await.unwrap().unwrap().into_data(), next);
    let metrics: Value =
        serde_json::from_slice(&query(&mut health, get("/metrics")).await.2).unwrap();
    assert_eq!(metrics["cache_hits"], 1);
    assert_eq!(metrics["misses"], 1);
    assert_eq!(metrics["delta_transfers"], 1);
    assert_eq!(metrics["full_transfers"], 5);
    assert_eq!(metrics["snapshots"], 1);
    assert_eq!(metrics["snapshot_bytes"], next.len());
    // Two HTTP uploads, one WS create, a WS FULL, a DELTA and its later
    // refill. The missed DELTA adds another packet but no forwarded body.
    assert_eq!(
        metrics["raw_bytes"],
        3 * first.len() + create.len() + 2 * next.len()
    );
    assert_eq!(
        metrics["wire_bytes"],
        3 * first.len() + create.len() + next.len() + 5 * 148 + 2 * delta_size
    );
    assert_eq!(metrics["saved_bytes"], 0);

    socket.send(Message::Text("control".into())).await.unwrap();
    assert_eq!(
        socket.next().await.unwrap().unwrap().to_text().unwrap(),
        "control"
    );
    echo.await.unwrap();
}

async fn interrupted_origin() {
    use std::io::{Read, Write};

    let origin = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let mut lab = Lab::prepare(origin.local_addr().unwrap());
    lab.start().await;
    let mut sender = lab.sender("client").await.unwrap();
    let generation = epoch(&mut sender).await;
    let expires = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap()
        .as_millis() as u64
        + 60000;

    // The first stream is aborted before origin headers, the second after
    // receiving a heartbeat. In both cases the gateway must close the origin.
    // A third stream stays open across SIGTERM and graceful H2 GOAWAY.
    for id in [21, 22, 23] {
        let (finish, go) = std::sync::mpsc::channel::<()>();
        let (sent, received) = tokio::sync::oneshot::channel();
        let listener = origin.try_clone().unwrap();
        listener.set_nonblocking(true).unwrap();
        let listener = TcpListener::from_std(listener).unwrap();
        let task = tokio::spawn(async move {
            let (conn, _) = listener.accept().await.unwrap();
            tokio::task::spawn_blocking(move || {
                let mut sock = conn.into_std().unwrap();
                sock.set_nonblocking(false).unwrap();
                sock.set_read_timeout(Some(Duration::from_secs(5))).unwrap();
                let mut buf = [0; 8192];
                let mut n = 0;
                loop {
                    let read = sock.read(&mut buf[n..]).unwrap();
                    assert!(read > 0);
                    n += read;
                    if buf[..n].windows(4).position(|v| v == b"\r\n\r\n")
                        .is_some_and(|i| n >= i + 4 + 44) {
                        break;
                    }
                }
                if id >= 22 {
                    sock.write_all(b"HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n4\r\n: \n\n\r\n").unwrap();
                }
                sent.send(()).unwrap();
                if id == 23 {
                    go.recv_timeout(Duration::from_secs(5)).unwrap();
                    sock.write_all(b"2\r\nok\r\n0\r\n\r\n").unwrap();
                    return;
                }
                match sock.read(&mut buf) {
                    Ok(0) => {}
                    Err(e) if e.kind() == io::ErrorKind::ConnectionReset => {}
                    other => panic!("origin still open after cancellation {other:?}"),
                }
            }).await.unwrap();
        });
        let mut request = packet("full_hex", &generation, id, expires);
        request[4] = 2;
        sender.ready().await.unwrap();
        let response = sender.send_request(post(request, "cancel"));
        if id == 21 {
            let mut pending = Box::pin(response);
            tokio::select! {
                _ = &mut pending => panic!("unexpected headers"),
                r = received => r.unwrap(),
            }
            drop(pending);
        } else {
            let mut stream = response.await.unwrap().into_body();
            received.await.unwrap();
            assert_eq!(
                stream
                    .frame()
                    .await
                    .unwrap()
                    .unwrap()
                    .into_data()
                    .unwrap()
                    .as_ref(),
                b": \n\n"
            );
            if id == 23 {
                let pid = lab.child.as_ref().unwrap().id().to_string();
                assert!(
                    Command::new("kill")
                        .args(["-TERM", &pid])
                        .status()
                        .unwrap()
                        .success()
                );
                timeout(Duration::from_secs(3), async {
                    while TcpStream::connect(lab.address).await.is_ok() {
                        sleep(Duration::from_millis(10)).await;
                    }
                })
                .await
                .unwrap();
                finish.send(()).unwrap();
                assert_eq!(stream.collect().await.unwrap().to_bytes().as_ref(), b"ok");
                task.await.unwrap();
                break;
            }
            drop(stream);
        }
        task.await.unwrap();
        let metrics: Value =
            serde_json::from_slice(&query(&mut sender, get("/metrics")).await.2).unwrap();
        assert_eq!(metrics["active_uploads"], 0);
        assert_eq!(metrics["snapshots"], 0);
        assert_eq!(metrics["origin_posts"], id - 20);
    }
}
