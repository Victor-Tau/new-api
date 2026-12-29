use crate::{
    admission::{Lease, Pool},
    config::Config,
    managed::Reporter,
    state::{Binding, Store, now_ms, random_id},
    wire::{Checked, Frame, HEADER, Id, MAX_ZSTD},
    ws,
};
use bytes::Bytes;
use futures_util::stream;
use http_body_util::{BodyExt, Full, StreamBody, combinators::UnsyncBoxBody};
use hyper::{
    HeaderMap, Method, Request, Response,
    body::{Body, Incoming},
    server::conn::http2,
    service::service_fn,
};
use hyper_util::{
    client::legacy::{Client, connect::HttpConnector},
    rt::{TokioExecutor, TokioIo, TokioTimer},
};
use serde_json::json;
use std::{
    convert::Infallible,
    io,
    sync::{
        Arc, Mutex,
        atomic::{AtomicU64, Ordering::Relaxed},
    },
    time::{Duration, Instant},
};
use tokio::{
    net::TcpListener,
    signal::unix::{SignalKind, signal},
    sync::{oneshot, watch},
    task::JoinSet,
    time::timeout,
};

const MIME: &str = "application/vnd.newapi.cpr-transfer.v1";
pub const IDLE: Duration = Duration::from_secs(90);
type Reply = Response<UnsyncBoxBody<Bytes, io::Error>>;
type OriginClient = Client<HttpConnector, Full<Bytes>>;

// Canceled CPU workers and early origin responses may outlive a request
// future. Keep its admission slot until all outstanding buffers are dropped.
struct Upload {
    data: Bytes,
    _slot: Arc<Lease>,
}

impl AsRef<[u8]> for Upload {
    fn as_ref(&self) -> &[u8] {
        &self.data
    }
}

pub struct Gateway {
    pub config: Config,
    epoch: Id,
    secret: Id,
    client: OriginClient,
    store: Mutex<Store>,
    cpu: Arc<Pool>,
    uploads: Arc<Pool>,
    pub websockets: Arc<Pool>,
    pub handshake_failures: AtomicU64,
    sockets: Arc<Pool>,
    h2: Arc<Pool>,
    exchanges: AtomicU64,
    forwards: AtomicU64,
    misses: AtomicU64,
    failures: AtomicU64,
    delta: AtomicU64,
    full: AtomicU64,
    raw_bytes: AtomicU64,
    wire_bytes: AtomicU64,
}

#[tokio::main(flavor = "multi_thread", worker_threads = 2)]
pub async fn run() -> anyhow::Result<()> {
    let cfg = Config::from_args()?;
    let (tls, pinned) = cfg.tls()?;
    let listener = TcpListener::bind(cfg.listen).await?;
    let mut origin = HttpConnector::new();
    origin.set_connect_timeout(Some(Duration::from_secs(2)));
    origin.set_nodelay(true);
    let client = Client::builder(TokioExecutor::new())
        .retry_canceled_requests(false)
        .pool_timer(TokioTimer::new())
        .pool_idle_timeout(Duration::from_secs(60))
        .pool_max_idle_per_host(8)
        .http1_max_buf_size(65536)
        .build(origin);
    let service = Arc::new(Gateway {
        client,
        store: Mutex::new(Store::new(cfg.snapshot_bytes)),
        sockets: Pool::new(cfg.connections),
        h2: Pool::new(cfg.h2_connections),
        websockets: Pool::new(cfg.ws_sessions),
        handshake_failures: AtomicU64::new(0),
        config: cfg,
        epoch: random_id(),
        secret: random_id(),
        cpu: Pool::new(1),
        uploads: Pool::new(2),
        exchanges: AtomicU64::new(0),
        forwards: AtomicU64::new(0),
        misses: AtomicU64::new(0),
        failures: AtomicU64::new(0),
        delta: AtomicU64::new(0),
        full: AtomicU64::new(0),
        raw_bytes: AtomicU64::new(0),
        wire_bytes: AtomicU64::new(0),
    });
    let mut stop = signal(SignalKind::terminate())?;
    let mut interrupt = signal(SignalKind::interrupt())?;
    let mut purge = signal(SignalKind::user_defined1())?;
    let mut cleanup = tokio::time::interval(Duration::from_millis(250));
    let reporter = Reporter::from_service();
    let mut sample = tokio::time::interval(Duration::from_secs(2));
    if let Some(report) = &reporter {
        report.started(service.epoch)?;
        report.sample(service.metrics())?;
        report.event("ready");
    }
    let (drain, _) = watch::channel(false);
    let mut tasks = JoinSet::new();
    loop {
        tokio::select! {
            _ = stop.recv() => break,
            _ = interrupt.recv() => break,
            _ = purge.recv() => {
                service.store.lock().unwrap().clear();
                if let Some(report) = &reporter {
                    let _ = report.sample(service.metrics());
                    report.event("cache_cleared");
                }
            }
            _ = sample.tick(), if reporter.is_some() => {
                if let Some(report) = &reporter {
                    let _ = report.sample(service.metrics());
                }
            }
            _ = cleanup.tick() => service.store.lock().unwrap().cleanup(now_ms(), Instant::now()),
            Some(_) = tasks.join_next(), if !tasks.is_empty() => {},
            // Leave excess TCP connections on the bounded listen queue. A task
            // completion wakes this loop, while shutdown remains selectable.
            accepted = listener.accept(), if service.sockets.has_capacity() => {
                let (tcp, _) = accepted?;
                let permit = service.sockets.enter().await;
                let mut shutdown = drain.subscribe();
                let (acceptor, peer, api) = (tls.clone(), pinned.clone(), service.clone());
                tasks.spawn(async move {
                    let _permit = permit;
                    let _ = tcp.set_nodelay(true);
                    let Ok(Ok(conn)) = timeout(Duration::from_secs(3), acceptor.accept(tcp)).await else {
                        return;
                    };
                    let session = conn.get_ref().1;
                    let expected = api.config.transfer_host.parse::<hyper::http::uri::Authority>().unwrap();
                    if session.peer_certificates().and_then(|certs| certs.first()) != Some(&peer)
                        || session.server_name() != Some(expected.host()) {
                        return;
                    }
                    match session.alpn_protocol() {
                        Some(b"h2") => {
                            let Some(_h2) = api.h2.try_enter() else { return };
                            let handler = service_fn(move |req| api.clone().handle(req));
                            let connection = http2::Builder::new(TokioExecutor::new())
                                .timer(TokioTimer::new())
                                .adaptive_window(false)
                                .initial_stream_window_size(2 << 20)
                                .initial_connection_window_size(8 << 20)
                                .max_concurrent_streams(16)
                                .max_header_list_size(32768)
                                .max_send_buf_size(65536)
                                .serve_connection(TokioIo::new(conn), handler);
                            tokio::pin!(connection);
                            tokio::select! {
                                _ = &mut connection => (),
                                _ = shutdown.changed() => {
                                    connection.as_mut().graceful_shutdown();
                                    let _ = connection.await;
                                }
                            }
                        }
                        Some(b"http/1.1") if api.config.private_ws => {
                            let _ = ws::session(conn, api).await;
                        }
                        _ => (),
                    }
                });
            }
        }
    }
    drop(listener);
    if let Some(report) = &reporter {
        report.event("draining");
    }
    let _ = drain.send(true);
    let _ = timeout(Duration::from_secs(115), async {
        while tasks.join_next().await.is_some() {}
    })
    .await;
    if let Some(report) = &reporter {
        report.event("stopped");
    }
    Ok(())
}

fn body(bytes: Bytes) -> UnsyncBoxBody<Bytes, io::Error> {
    Full::new(bytes).map_err(|e| match e {}).boxed_unsync()
}

fn control(status: u16, result: &str, code: Option<&str>) -> Reply {
    let mut builder = Response::builder()
        .status(status)
        .header("cache-control", "no-store")
        .header("content-length", "0")
        .header("x-cprt-result", result);
    if let Some(reason) = code {
        builder = builder.header("x-cprt-code", reason);
    }
    builder.body(body(Bytes::new())).unwrap()
}

fn reply_id(reply: &mut Reply, frame: &Frame, epoch: Id) {
    let h = reply.headers_mut();
    h.insert("x-cprt-tx", hex::encode(frame.tx).parse().unwrap());
    h.insert("x-cprt-epoch", hex::encode(epoch).parse().unwrap());
    h.insert("x-cprt-exchange", (frame.exchange as u16).into());
}

fn stream_body(incoming: Incoming, lease: Arc<()>) -> UnsyncBoxBody<Bytes, io::Error> {
    // One pull per downstream poll. Dropping this stream also drops the origin
    // body. Never forward trailers (in particular, no late control fields).
    let data = stream::try_unfold((incoming, lease), |(mut source, lease)| async move {
        match timeout(IDLE, source.frame()).await {
            Ok(None) => Ok(None),
            Ok(Some(Ok(frame))) if frame.is_data() => Ok(Some((frame, (source, lease)))),
            Ok(Some(Ok(_))) => Ok(None),
            Ok(Some(Err(_))) => Err(io::Error::other("origin read interrupted")),
            Err(_) => Err(io::ErrorKind::TimedOut.into()),
        }
    });
    StreamBody::new(data).boxed_unsync()
}

pub fn single<'a>(headers: &'a HeaderMap, name: &str) -> Checked<&'a str> {
    let mut values = headers.get_all(name).iter();
    let first = values.next().ok_or("bad_header")?;
    if values.next().is_some() {
        return Err("bad_header");
    }
    first.to_str().map_err(|_| "bad_header")
}

pub fn authorize(headers: &HeaderMap) -> Checked<()> {
    let key = single(headers, "authorization")?
        .strip_prefix("Bearer ")
        .ok_or("unauthorized")?;
    if key.is_empty() || !key.bytes().all(|b| b.is_ascii_graphic() && b != b',') {
        return Err("unauthorized");
    }
    Ok(())
}

pub fn clean(headers: &HeaderMap) -> HeaderMap {
    let mut output = HeaderMap::new();
    for (name, value) in headers {
        let k = name.as_str();
        if matches!(
            k,
            "host"
                | "connection"
                | "cookie"
                | "set-cookie"
                | "proxy-authorization"
                | "proxy-authenticate"
                | "proxy-connection"
                | "forwarded"
                | "x-real-ip"
                | "te"
                | "trailer"
                | "transfer-encoding"
                | "upgrade"
                | "keep-alive"
                | "via"
        ) || k.starts_with("x-cprt-")
            || k.starts_with("x-forwarded-")
            || k.starts_with("sec-websocket-")
            || headers
                .get_all("connection")
                .iter()
                .filter_map(|s| s.to_str().ok())
                .flat_map(|s| s.split(','))
                .any(|s| s.trim().eq_ignore_ascii_case(k))
        {
            continue;
        }
        output.append(name.clone(), value.clone());
    }
    output
}

fn json_media(content: &str) -> bool {
    let mut parts = content.split(';');
    if !parts
        .next()
        .is_some_and(|v| v.trim().eq_ignore_ascii_case("application/json"))
    {
        return false;
    }
    let Some(param) = parts.next() else {
        return true;
    };
    let Some((name, value)) = param.split_once('=') else {
        return false;
    };
    parts.next().is_none()
        && name.trim().eq_ignore_ascii_case("charset")
        && (value.trim().eq_ignore_ascii_case("utf-8")
            || value.trim().eq_ignore_ascii_case("\"utf-8\""))
}

fn origin_headers(headers: &HeaderMap, cfg: &Config) -> Checked<HeaderMap> {
    authorize(headers)?;
    let content = single(headers, "x-cprt-origin-content-type")?;
    if !json_media(content)
        || single(headers, "content-type")? != MIME
        || single(headers, "accept-encoding")? != "identity"
        || headers.len() > 128
    {
        return Err("bad_header");
    }
    for key in headers.keys() {
        let k = key.as_str();
        if k.starts_with("x-cprt-")
            && k != "x-cprt-origin-content-type"
            && !(cfg.multi_copy && k == "x-cprt-copies")
            || matches!(
                k,
                "content-encoding"
                    | "content-md5"
                    | "signature"
                    | "signature-input"
                    | "digest"
                    | "content-digest"
                    | "idempotency-key"
                    | "x-idempotency-key"
                    | "trailer"
                    | "expect"
            )
        {
            return Err("bad_header");
        }
    }
    let mut origin = clean(headers);
    origin.remove("content-length");
    origin.insert("content-type", content.parse().map_err(|_| "bad_header")?);
    origin.insert("host", cfg.origin_host.parse().map_err(|_| "bad_header")?);
    Ok(origin)
}

async fn read_packet(mut source: Incoming, len: usize) -> Checked<Bytes> {
    let mut data = Vec::with_capacity(len);
    while let Some(frame) = timeout(Duration::from_secs(10), source.frame())
        .await
        .map_err(|_| "timeout")?
    {
        let part = frame
            .map_err(|_| "short_read")?
            .into_data()
            .map_err(|_| "trailer")?;
        if part.len() > len - data.len() {
            return Err("too_large");
        }
        data.extend_from_slice(&part);
    }
    if data.len() != len {
        return Err("short_read");
    }
    Ok(data.into())
}

impl Gateway {
    async fn handle(self: Arc<Self>, req: Request<Incoming>) -> Result<Reply, Infallible> {
        let mut frame = None;
        let mut reply = match self.route(req, &mut frame).await {
            Ok(response) => response,
            Err(code) => {
                self.failures.fetch_add(1, Relaxed);
                match code {
                    "busy" | "remote_upload_busy" => control(503, "rejected", Some(code)),
                    "too_large" => control(413, "rejected", Some(code)),
                    "unauthorized" | "scope_denied" => control(403, "rejected", Some(code)),
                    "duplicate_tx" | "epoch_changed" => control(409, "rejected", Some(code)),
                    "origin_timeout" => control(504, "unknown", Some(code)),
                    "origin_io" => control(502, "unknown", Some(code)),
                    _ => control(400, "rejected", Some(code)),
                }
            }
        };
        if let Some(frame) = frame {
            reply_id(&mut reply, &frame, self.epoch);
        }
        Ok(reply)
    }

    // Compare the bytes of validated CPR packets with the raw bytes that
    // actually advanced to forwarding. Failed DELTAs also cost bandwidth.
    fn transferred(&self, frame: &Frame, wire: usize, missing: bool) {
        self.wire_bytes.fetch_add(wire as u64, Relaxed);
        if missing {
            self.misses.fetch_add(1, Relaxed);
            return;
        }
        self.raw_bytes.fetch_add(frame.raw_len as u64, Relaxed);
        if frame.delta() {
            self.delta.fetch_add(1, Relaxed);
        } else {
            self.full.fetch_add(1, Relaxed);
        }
    }

    fn metrics(&self) -> serde_json::Value {
        let (transactions, snapshots, bytes) = self.store.lock().unwrap().stats();
        let hits = self.delta.load(Relaxed);
        let raw = self.raw_bytes.load(Relaxed);
        let wire = self.wire_bytes.load(Relaxed);
        let saved = raw.saturating_sub(wire);
        json!({
            "transactions":transactions, "snapshots":snapshots, "snapshot_bytes":bytes,
            "exchanges":self.exchanges.load(Relaxed), "origin_posts":self.forwards.load(Relaxed),
            "misses":self.misses.load(Relaxed), "failures":self.failures.load(Relaxed),
            "active_uploads":self.uploads.current(),
            "active_ws":self.websockets.current(),
            "cache_hits":hits, "delta_transfers":hits,
            "full_transfers":self.full.load(Relaxed), "saved_bytes":saved,
            "raw_bytes":raw, "wire_bytes":wire,
        })
    }

    fn read_only(&self, path: &str) -> Checked<Reply> {
        let cfg = &self.config;
        let value = match path {
            "/transfer/v1/capabilities" => {
                let mut routes = vec!["responses", "alpha/search"];
                if cfg.chat {
                    routes.push("chat/completions");
                }
                json!({
                    "version":1, "epoch":hex::encode(self.epoch), "routes":routes,
                    "codecs":["identity","zstd"], "max_raw_bytes":cfg.max_raw_bytes(),
                    "max_frame_bytes":cfg.max_raw_bytes() + HEADER, "max_zstd_bytes":MAX_ZSTD,
                    "snapshot_ttl_ms":cfg.snapshot_ttl_ms, "cache_enabled":cfg.snapshot_bytes > 0,
                    "multi_copy":cfg.multi_copy, "private_ws":cfg.private_ws, "chat":cfg.chat,
                    "ws_delta":cfg.private_ws && cfg.snapshot_bytes>0, "moved_images":cfg.moved_images,
                    "transport":cfg.transport(), "managed_policy":cfg.has_policy(),
                })
            }
            "/livez" | "/readyz" => json!({"ready":true}),
            "/metrics" => {
                // Resource counters are only included in the mTLS response.
                let mut m = self.metrics();
                for (name, pool) in [
                    ("ws", &self.websockets),
                    ("uploads", &self.uploads),
                    ("decode", &self.cpu),
                    ("connections", &self.sockets),
                    ("h2", &self.h2),
                ] {
                    m[format!("active_{name}")] = pool.current().into();
                    m[format!("limit_{name}")] = pool.limit.into();
                    m[format!("peak_{name}")] = pool.peak.load(Relaxed).into();
                    m[format!("{name}_wait_us")] = pool.wait_us.load(Relaxed).into();
                    m[format!("{name}_held_us")] = pool.held_us.load(Relaxed).into();
                }
                m["ws_session_busy"] = self.websockets.refused.load(Relaxed).into();
                m["ws_handshake_failures"] = self.handshake_failures.load(Relaxed).into();
                m["remote_upload_busy"] = self.uploads.refused.load(Relaxed).into();
                m["h2_busy"] = self.h2.refused.load(Relaxed).into();
                m
            }
            _ => return Err("bad_route"),
        };
        Ok(Response::builder()
            .header("cache-control", "no-store")
            .header("content-type", "application/json")
            .body(body(value.to_string().into()))
            .unwrap())
    }

    async fn route(&self, req: Request<Incoming>, parsed: &mut Option<Frame>) -> Checked<Reply> {
        let (parts, source) = req.into_parts();
        let cfg = &self.config;
        if parts.uri.scheme_str() != Some("https")
            || parts.uri.authority().map(|a| a.as_str()) != Some(cfg.transfer_host.as_str())
            || parts.uri.query().is_some()
            || (parts.headers.contains_key("host")
                && single(&parts.headers, "host")? != cfg.transfer_host)
        {
            return Err("bad_target");
        }
        if parts.method == Method::GET && source.is_end_stream() {
            return self.read_only(parts.uri.path());
        }
        let path = match (parts.method, parts.uri.path()) {
            (Method::POST, "/transfer/v1/responses") => "/v1/responses",
            (Method::POST, "/transfer/v1/alpha/search") => "/v1/alpha/search",
            (Method::POST, "/transfer/v1/chat/completions") if cfg.chat => "/v1/chat/completions",
            _ => return Err("bad_route"),
        };
        let headers = origin_headers(&parts.headers, cfg)?;
        let copies = if parts.headers.contains_key("x-cprt-copies") {
            Some(single(&parts.headers, "x-cprt-copies")?)
        } else {
            None
        };
        let size = single(&parts.headers, "content-length")?
            .parse::<usize>()
            .map_err(|_| "bad_header")?;
        if !(HEADER..=HEADER + cfg.max_raw_bytes()).contains(&size) {
            return Err("too_large");
        }
        let slot = Arc::new(
            timeout(Duration::from_millis(50), self.uploads.enter())
                .await
                .map_err(|_| {
                    self.uploads.refused.fetch_add(1, Relaxed);
                    "remote_upload_busy"
                })?,
        );
        self.exchanges.fetch_add(1, Relaxed);
        let generation = self.store.lock().unwrap().generation;
        let packet = timeout(Duration::from_secs(60), read_packet(source, size))
            .await
            .map_err(|_| "timeout")??;
        let frame = parsed.insert(Frame::parse(
            &packet[..HEADER],
            size,
            self.epoch,
            now_ms(),
            copies,
            cfg.max_raw_bytes(),
        )?);
        if path == "/v1/alpha/search" && !frame.identity_no_store() {
            return Err("bad_frame");
        }
        let binding = Binding::new(frame, path, &headers, self.secret);
        let payload = Bytes::from_owner(Upload {
            data: packet.slice(HEADER..),
            _slot: slot.clone(),
        });
        drop(packet);
        let (restored, lease) = self.decode(frame, payload, binding).await?;
        self.transferred(frame, size, restored.is_none());
        let Some(raw) = restored else {
            let mut resp = control(409, "miss_not_sent", None);
            resp.headers_mut()
                .insert("x-cprt-base", hex::encode(frame.base).parse().unwrap());
            return Ok(resp);
        };

        let upload = Bytes::from_owner(Upload {
            data: raw.clone(),
            _slot: slot.clone(),
        });
        let mut upstream = Request::post(format!("{}{path}", cfg.origin))
            .body(Full::new(upload))
            .map_err(|_| "bad_target")?;
        *upstream.headers_mut() = headers;
        let started = Instant::now();
        self.forwards.fetch_add(1, Relaxed);
        let response = timeout(IDLE, self.client.request(upstream))
            .await
            .map_err(|_| "origin_timeout")?
            .map_err(|_| "origin_io")?;
        let (parts, source) = response.into_parts();
        let mut reply = Response::builder()
            .status(parts.status)
            .body(stream_body(source, lease))
            .unwrap();
        let h = reply.headers_mut();
        *h = clean(&parts.headers);
        h.remove("authorization");
        h.insert("x-cprt-result", "origin".parse().unwrap());
        if parts.status == 200 && !frame.no_store && cfg.snapshot_bytes > 0 {
            let ttl = Duration::from_millis(cfg.snapshot_ttl_ms)
                .min(Duration::from_secs(120).saturating_sub(started.elapsed()));
            let id = self
                .store
                .lock()
                .unwrap()
                .publish(binding.owner, raw, ttl, generation);
            if let Some(id) = id {
                h.insert("x-cprt-snapshot", hex::encode(id).parse().unwrap());
                h.insert("x-cprt-ttl-ms", (ttl.as_millis() as u64).into());
            }
        }
        Ok(reply)
    }

    async fn decode(
        &self,
        frame: &Frame,
        payload: Bytes,
        binding: Binding,
    ) -> Checked<(Option<Bytes>, Arc<()>)> {
        let reference = self.store.lock().unwrap().claim(frame, binding, now_ms())?;
        let permit = self.cpu.enter().await;
        let work = frame.clone();
        // Dropping a service future cancels the oneshot receiver. A blocking
        // worker observes this between bounded chunks and owns the CPU permit.
        let (tx, rx) = oneshot::channel();
        tokio::task::spawn_blocking(move || {
            let _permit = permit;
            let result = work.restore(&payload, reference.as_ref().map(|s| s.bytes()), || {
                tx.is_closed()
            });
            let _ = tx.send(result);
        });
        let restored = rx.await.map_err(|_| "cancelled")??;
        let lease = self
            .store
            .lock()
            .unwrap()
            .verified(frame, restored.is_none(), now_ms())?;
        Ok((restored, lease))
    }

    pub async fn create_message(
        &self,
        packet: Bytes,
        headers: &HeaderMap,
        session: Id,
    ) -> Checked<(Option<Bytes>, Option<Bytes>)> {
        // Each socket processes one create at a time, independent of HTTP upload slots.
        self.exchanges.fetch_add(1, Relaxed);
        let cfg = &self.config;
        let generation = self.store.lock().unwrap().generation;
        let (frame, offset) = Frame::parse_ws(
            &packet,
            self.epoch,
            now_ms(),
            cfg.multi_copy,
            cfg.max_raw_bytes(),
        )?;
        if !frame.no_store && cfg.snapshot_bytes == 0 {
            return Err("bad_frame");
        }
        let binding = Binding::for_ws(&frame, headers, self.secret, session);
        let (raw, _lease) = self.decode(&frame, packet.slice(offset..), binding).await?;
        self.transferred(&frame, packet.len(), raw.is_none());
        if frame.no_store {
            return Ok((raw, None));
        }

        // The authenticated peer sees exactly one hop-local receipt. A MISS
        // never reaches CPR and only its original transaction may refill.
        let mut receipt = [0; 40];
        receipt[4..20].copy_from_slice(&frame.tx);
        if let Some(bytes) = &raw {
            receipt[..4].copy_from_slice(b"CPA1");
            let ttl = Duration::from_millis(cfg.snapshot_ttl_ms);
            let snapshot =
                self.store
                    .lock()
                    .unwrap()
                    .publish(binding.owner, bytes.clone(), ttl, generation);
            if let Some(id) = snapshot {
                receipt[20..36].copy_from_slice(&id);
                receipt[36..].copy_from_slice(&(cfg.snapshot_ttl_ms as u32).to_be_bytes());
            }
        } else {
            receipt[..4].copy_from_slice(b"CPM1");
            receipt[20..36].copy_from_slice(&frame.base);
        }
        Ok((raw, Some(Bytes::copy_from_slice(&receipt))))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn private_and_hop_headers_are_never_relayed() {
        assert!(json_media("application/json; Charset = \"UTF-8\""));
        assert!(!json_media(
            "application/json; charset=utf-8; charset=utf-8"
        ));
        assert!(!json_media("application/json; charset=latin1"));
        let mut h = HeaderMap::new();
        for key in [
            "connection",
            "x-cprt-result",
            "x-cprt-tx",
            "x-forwarded-for",
            "proxy-authorization",
            "host",
            "x-private",
        ] {
            h.insert(key, "x-private".parse().unwrap());
        }
        h.insert("retry-after", "2".parse().unwrap());
        h.insert("x-gateway-request-id", "test".parse().unwrap());
        let clean = clean(&h);
        assert_eq!(clean.len(), 2);
        assert_eq!(clean["retry-after"], "2");
        assert_eq!(clean["x-gateway-request-id"], "test");
        assert!(authorize(&h).is_err());
        h.insert("authorization", "Bearer test".parse().unwrap());
        assert!(authorize(&h).is_ok());
        h.append("authorization", "Bearer test".parse().unwrap());
        assert!(authorize(&h).is_err());
    }
}
