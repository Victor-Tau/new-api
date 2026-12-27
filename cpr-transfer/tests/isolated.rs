//! Disposable CA, loopback only, in-process origin. No deployment settings.
use bytes::Bytes;
use futures_util::{SinkExt, StreamExt};
use http_body_util::{BodyExt, Full};
use hyper::{
    HeaderMap, Request, Response, body::Incoming, client::conn::http2::{self, SendRequest},
    server::conn::http1, service::service_fn,
};
use hyper_util::rt::{TokioExecutor, TokioIo};
use serde_json::{Value, json};
use std::{
    fs, io, net::SocketAddr, path::PathBuf, process::{Child, Command, Stdio},
    sync::{Arc, atomic::{AtomicUsize, Ordering::SeqCst}},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::{
    net::{TcpListener, TcpStream},
    time::{sleep, timeout},
};
use tokio_rustls::{
    TlsConnector, client::TlsStream,
    rustls::{
        ClientConfig, RootCertStore,
        pki_types::{CertificateDer, PrivateKeyDer, pem::PemObject},
    },
};
use tokio_tungstenite::{accept_async, client_async, tungstenite::{Message, client::IntoClientRequest}};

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
        let mut id = [0;16];
        getrandom::fill(&mut id).unwrap();
        let home = std::env::temp_dir().join(format!("cprt-{}", hex::encode(id)));
        fs::create_dir(&home).unwrap();
        let reservation = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let address = reservation.local_addr().unwrap();
        let lab = Self { home, address, child: None };
        let openssl = |args: &[&str]| {
            assert!(Command::new("openssl").current_dir(&lab.home)
                .args(args).stdout(Stdio::null()).stderr(Stdio::null()).status().unwrap().success());
        };
        openssl(&["req", "-new", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
            "-nodes", "-subj", "/CN=Synthetic CA", "-days", "1", "-keyout", "ca.key",
            "-out", "ca.pem", "-addext", "basicConstraints=critical,CA:TRUE"]);
        for (i, name) in ["server","client","other"].iter().enumerate() {
            openssl(&["req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
                "-nodes", "-subj", &format!("/CN={name}"), "-keyout", &format!("{name}.key"),
                "-out", "leaf.csr"]);
            let purpose = if i == 0 { "serverAuth" } else { "clientAuth" };
            fs::write(lab.home.join("ext"), format!("basicConstraints=CA:FALSE\nsubjectAltName=DNS:{HOST}\nextendedKeyUsage={purpose}\n")).unwrap();
            openssl(&["x509", "-req", "-in", "leaf.csr", "-CA", "ca.pem", "-CAkey", "ca.key",
                "-set_serial", &(i+1).to_string(), "-days", "1", "-extfile", "ext",
                "-out", &format!("{name}.pem")]);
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
        self.child = Some(Command::new(env!("CARGO_BIN_EXE_cpr-transfer"))
            .current_dir(&self.home)
            .args(["--config", "config.json"]).spawn().unwrap());
        timeout(Duration::from_secs(5), async {
            loop {
                if TcpStream::connect(self.address).await.is_ok() {
                    break;
                }
                assert!(self.child.as_mut().unwrap().try_wait().unwrap().is_none());
                sleep(Duration::from_millis(10)).await;
            }
        }).await.unwrap();
    }

    async fn tls(&self, name: &str, alpn: &[u8]) -> anyhow::Result<TlsStream<TcpStream>> {
        let mut roots = RootCertStore::empty();
        roots.add(CertificateDer::from_pem_file(self.home.join("ca.pem"))?)?;
        let provider = Arc::new(tokio_rustls::rustls::crypto::ring::default_provider());
        let mut cfg = ClientConfig::builder_with_provider(provider)
            .with_protocol_versions(&[&tokio_rustls::rustls::version::TLS13])?
            .with_root_certificates(roots)
            .with_client_auth_cert(
                vec![CertificateDer::from_pem_file(self.home.join(format!("{name}.pem")))?],
                PrivateKeyDer::from_pem_file(self.home.join(format!("{name}.key")))?,
            )?;
        cfg.alpn_protocols.push(alpn.to_owned());
        let stream = TcpStream::connect(self.address).await?;
        Ok(TlsConnector::from(Arc::new(cfg)).connect(HOST.try_into()?, stream).await?)
    }

    async fn sender(&self, name: &str) -> anyhow::Result<Sender> {
        let tls = self.tls(name, b"h2").await?;
        let (client, conn) = http2::handshake(TokioExecutor::new(), TokioIo::new(tls)).await?;
        tokio::spawn(async move { let _ = conn.await; });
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
        .body(Full::new(data.into())).unwrap()
}

fn get(path: &str) -> Request<Full<Bytes>> {
    Request::get(format!("https://{HOST}{path}")).body(Full::new(Bytes::new())).unwrap()
}

async fn query(client: &mut Sender, req: Request<Full<Bytes>>) -> (u16, HeaderMap, Bytes) {
    client.ready().await.unwrap();
    let response = client.send_request(req).await.unwrap();
    let (parts, body) = response.into_parts();
    (parts.status.as_u16(), parts.headers, body.collect().await.unwrap().to_bytes())
}

async fn epoch(client: &mut Sender) -> Vec<u8> {
    let (status, _, bytes) = query(client, get("/transfer/v1/capabilities")).await;
    assert_eq!(status, 200);
    let capabilities: Value = serde_json::from_slice(&bytes).unwrap();
    hex::decode(capabilities["epoch"].as_str().unwrap()).unwrap()
}

async fn mock(req: Request<Incoming>, calls: Arc<AtomicUsize>) -> io::Result<Response<Full<Bytes>>> {
    calls.fetch_add(1, SeqCst);
    let (parts, body) = req.into_parts();
    assert_eq!(parts.uri.path(), "/v1/responses");
    assert_eq!(parts.headers["host"], "origin.test");
    assert_eq!(parts.headers["content-type"], "application/json");
    assert_eq!(parts.headers["authorization"], AUTH);
    assert!(!parts.headers.keys().any(|name| name.as_str().starts_with("x-cprt-")));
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
        .body(Full::new(raw)).unwrap())
}

#[tokio::test]
async fn isolated_h2_and_ws() {
    timeout(Duration::from_secs(45), exercise()).await.unwrap();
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
                let _ = http1::Builder::new().serve_connection(TokioIo::new(tcp), svc).await;
            });
        }
    });
    if let Ok(mut denied) = lab.sender("other").await {
        assert!(denied.send_request(get("/readyz")).await.is_err());
    }
    let mut client = lab.sender("client").await.unwrap();
    let first_epoch = epoch(&mut client).await;
    let expires = SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_millis() as u64 + 60000;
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
    assert_eq!(calls.load(SeqCst), 0);
    let mut private = frame("full_hex", 3);
    private[4] = 2;
    let (status, h, raw) = query(&mut client, post(private, "ok")).await;
    assert_eq!(status, 200);
    assert_eq!(raw, first);
    assert!(!h.contains_key("x-cprt-snapshot"));
    let metrics: Value = serde_json::from_slice(&query(&mut client, get("/metrics")).await.2).unwrap();
    assert_eq!(metrics["snapshots"], 0);

    let (status, h, raw) = query(&mut client, post(frame("full_hex",4), "ok")).await;
    assert_eq!(status, 200);
    assert_eq!(raw, first);
    assert_eq!(h["x-cprt-result"], "origin");
    assert!(!h.contains_key("x-cprt-base"));
    let base = hex::decode(h["x-cprt-snapshot"].as_bytes()).unwrap();
    let mut delta = frame("delta_hex",5);
    delta[72..88].copy_from_slice(&base);
    let mut mismatch = delta.clone();
    mismatch[24] += 1;
    mismatch[40] += 1;
    assert_eq!(query(&mut client, post(mismatch, "ok")).await.0, 403);
    assert_eq!(query(&mut client, post(delta.clone(), "ok")).await.2, next);
    assert_eq!(query(&mut client, post(delta.clone(), "ok")).await.0, 409);
    // 64 bytes cannot hold both bodies. Referencing the evicted base now
    // authorizes exactly one recovery with the original header binding.
    delta[24..40].fill(6);
    let (status, h, raw) = query(&mut client, post(delta, "ok")).await;
    assert_eq!(status, 409);
    assert_eq!(h["x-cprt-result"], "miss_not_sent");
    assert!(raw.is_empty());
    assert_eq!(query(&mut client, post(frame("recovery_hex",6), "drop")).await.0, 409);
    assert_eq!(query(&mut client, post(frame("recovery_hex",6), "ok")).await.2, next);
    assert_eq!(query(&mut client, post(frame("recovery_hex",6), "ok")).await.0, 409);
    assert_eq!(calls.load(SeqCst), 4);

    let (status, h, _) = query(&mut client, post(frame("full_hex",7), "reject")).await;
    assert_eq!(status, 409);
    assert_eq!(h["x-cprt-result"], "origin");
    let (status, h, _) = query(&mut client, post(frame("full_hex",8), "drop")).await;
    assert_eq!(status, 502);
    assert_eq!(h["x-cprt-result"], "unknown");
    assert_eq!(query(&mut client, post(frame("full_hex",8), "ok")).await.0, 409);
    assert_eq!(calls.load(SeqCst), 6);
    lab.start().await;
    let mut new_client = lab.sender("client").await.unwrap();
    assert_ne!(epoch(&mut new_client).await, first_epoch);
    assert_eq!(query(&mut new_client, post(frame("full_hex",9), "ok")).await.0, 409);
    assert_eq!(calls.load(SeqCst), 6);
    server.abort();
    let _ = server.await;
    drop(lab);

    let ws_origin = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut ws_lab = Lab::prepare(ws_origin.local_addr().unwrap());
    ws_lab.start().await;
    let echo = tokio::spawn(async move {
        let (tcp, _) = ws_origin.accept().await.unwrap();
        let mut socket = accept_async(tcp).await.unwrap();
        for _ in 0..2 {
            let incoming = socket.next().await.unwrap().unwrap();
            assert!(incoming.is_text());
            socket.send(incoming).await.unwrap();
        }
    });
    let mut health = ws_lab.sender("client").await.unwrap();
    let ws_epoch = epoch(&mut health).await;
    let tls = ws_lab.tls("client", b"http/1.1").await.unwrap();
    let mut req = format!("wss://{HOST}/transfer/v1/ws").into_client_request().unwrap();
    req.headers_mut().insert("authorization", AUTH.parse().unwrap());
    let (mut socket, _) = client_async(req, tls).await.unwrap();
    let mut binary = packet("full_hex", &ws_epoch, 10, expires);
    binary[4] = 2;
    socket.send(Message::Binary(binary.into())).await.unwrap();
    assert_eq!(socket.next().await.unwrap().unwrap().into_data(), first);
    socket.send(Message::Text("control".into())).await.unwrap();
    assert_eq!(socket.next().await.unwrap().unwrap().to_text().unwrap(), "control");
    echo.await.unwrap();
}
