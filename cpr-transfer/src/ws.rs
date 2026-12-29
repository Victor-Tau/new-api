//! A successful mTLS upgrade owns exactly one native CPR connection.
//! There is no pooling or reconnect on this path, and no message is replayed.
use crate::{
    admission::Lease,
    gateway::{Gateway, IDLE, authorize, clean, single},
    state::random_id,
    wire::HEADER,
};
use anyhow::{Result, anyhow, ensure};
use bytes::Bytes;
use futures_util::{SinkExt, StreamExt};
use http_body_util::Full;
use hyper::{
    HeaderMap, Method, Request, Response,
    body::{Body, Incoming},
    server::conn::http1,
    service::service_fn,
};
use hyper_util::rt::TokioIo;
use std::{
    convert::Infallible,
    sync::{Arc, atomic::Ordering::Relaxed},
    time::Duration,
};
use tokio::{net::TcpStream, sync::mpsc, time::timeout};
use tokio_rustls::server::TlsStream;
use tokio_tungstenite::{
    WebSocketStream, client_async_with_config,
    tungstenite::{
        Error, Message,
        client::IntoClientRequest,
        handshake::derive_accept_key,
        protocol::{Role, WebSocketConfig},
    },
};

type Socket = WebSocketStream<TcpStream>;
type Upgrade = (Socket, HeaderMap, Lease);
type Handshake = Response<Full<Bytes>>;

// Only request size is configurable. Keep the existing limit on native responses.
const RESPONSE_LIMIT: usize = 24 << 20;

fn limits(read: usize, write: usize) -> WebSocketConfig {
    let mut cfg = WebSocketConfig::default();
    cfg.max_message_size = Some(read + HEADER);
    cfg.max_frame_size = cfg.max_message_size;
    cfg.write_buffer_size = 32 << 10;
    cfg.max_write_buffer_size = write + (128 << 10);
    cfg
}

async fn handshake(
    req: Request<Incoming>,
    api: Arc<Gateway>,
    tx: mpsc::Sender<Option<Upgrade>>,
) -> Result<Handshake> {
    let h = req.headers();
    ensure!(
        req.method() == Method::GET
            && req.uri() == "/transfer/v1/ws"
            && req.body().is_end_stream()
            && single(h, "host") == Ok(api.config.transfer_host.as_str())
            && single(h, "upgrade").is_ok_and(|v| v.eq_ignore_ascii_case("websocket"))
            && single(h, "connection").is_ok_and(|v| v.eq_ignore_ascii_case("upgrade"))
            && single(h, "sec-websocket-version") == Ok("13")
            && !h.contains_key("sec-websocket-extensions")
            && !h.contains_key("origin")
            && !h.keys().any(|name| name.as_str().starts_with("x-cprt-"))
            && authorize(h).is_ok(),
        "rejected handshake"
    );
    let key = single(h, "sec-websocket-key").map_err(|_| anyhow!("missing key"))?;
    // A canonical 16-byte WebSocket nonce has 22 base64 digits, with
    // exactly two data bits in the final digit.
    let bytes = key.as_bytes();
    ensure!(
        bytes.len() == 24
            && bytes.ends_with(b"==")
            && bytes[..21]
                .iter()
                .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'+' | b'/'))
            && b"AQgw".contains(&bytes[21]),
        "invalid key"
    );
    let Some(slot) = api.websockets.try_enter() else {
        tx.try_send(None).map_err(|_| anyhow!("upgrade closed"))?;
        return Ok(Response::builder()
            .status(503)
            .header("x-cprt-result", "rejected")
            .header("x-cprt-code", "ws_session_busy")
            .header("cache-control", "no-store")
            .header("content-length", "0")
            .header("retry-after", "1")
            .body(Full::new(Bytes::new()))?);
    };
    let mut target =
        format!("ws://{}/v1/responses", api.config.origin_host).into_client_request()?;
    let mut business = clean(h);
    business.remove("content-length");
    for (name, value) in &business {
        target.headers_mut().append(name.clone(), value.clone());
    }
    if let Some(protocol) = h.get("sec-websocket-protocol") {
        target
            .headers_mut()
            .insert("sec-websocket-protocol", protocol.clone());
    }

    let tcp = timeout(
        Duration::from_secs(2),
        TcpStream::connect(api.config.origin_addr()?),
    )
    .await??;
    tcp.set_nodelay(true)?;
    let (origin, response) = match client_async_with_config(
        target,
        tcp,
        Some(limits(RESPONSE_LIMIT, api.config.max_raw_bytes())),
    )
    .await
    {
        Ok(ok) => ok,
        Err(Error::Http(rejected)) => {
            let (parts, content) = rejected.into_parts();
            let mut reply = Response::builder()
                .status(parts.status)
                .body(Full::new(content.unwrap_or_default().into()))?;
            *reply.headers_mut() = clean(&parts.headers);
            reply.headers_mut().remove("content-length");
            reply.headers_mut().remove("authorization");
            return Ok(reply);
        }
        Err(_) => return Err(anyhow!("origin unavailable")),
    };
    let mut reply = Response::builder()
        .status(101)
        .body(Full::new(Bytes::new()))?;
    let reply_headers = reply.headers_mut();
    *reply_headers = clean(response.headers());
    reply_headers.remove("content-length");
    reply_headers.remove("authorization");
    reply_headers.insert("connection", "Upgrade".parse()?);
    reply_headers.insert("upgrade", "websocket".parse()?);
    reply_headers.insert(
        "sec-websocket-accept",
        derive_accept_key(key.as_bytes()).parse()?,
    );
    if let Some(protocol) = response.headers().get("sec-websocket-protocol") {
        reply_headers.insert("sec-websocket-protocol", protocol.clone());
    }
    tx.try_send(Some((origin, business, slot)))
        .map_err(|_| anyhow!("upgrade closed"))?;
    Ok(reply)
}

pub async fn session(tls: TlsStream<TcpStream>, api: Arc<Gateway>) -> Result<()> {
    let (tx, mut rx) = mpsc::channel(1);
    let svc = api.clone();
    let handler = service_fn(move |req| {
        let handshake = handshake(req, svc.clone(), tx.clone());
        async move {
            let reply = handshake.await.unwrap_or_else(|_| {
                Response::builder()
                    .status(403)
                    .body(Full::new(Bytes::new()))
                    .unwrap()
            });
            Ok::<_, Infallible>(reply)
        }
    });
    let result = timeout(
        Duration::from_secs(5),
        http1::Builder::new()
            .max_buf_size(32768)
            .keep_alive(false)
            .serve_connection(TokioIo::new(tls), handler)
            .without_shutdown(),
    )
    .await;
    let (parts, (mut origin, headers, _slot)) = match (result, rx.try_recv()) {
        (Ok(Ok(parts)), Ok(Some(upgrade))) => (parts, upgrade),
        (_, Ok(None)) => return Ok(()),
        _ => {
            api.handshake_failures.fetch_add(1, Relaxed);
            return Err(anyhow!("upgrade failed"));
        }
    };
    let mut peer = WebSocketStream::from_partially_read(
        parts.io.into_inner(),
        parts.read_buf.to_vec(),
        Role::Server,
        Some(limits(api.config.max_raw_bytes(), RESPONSE_LIMIT)),
    )
    .await;
    let session = random_id();
    loop {
        tokio::select! {
            message = peer.next() => {
                let Some(message) = message else { break };
                let event = match message? {
                    Message::Binary(packet) => {
                        let (bytes, receipt) = api.create_message(packet, &headers, session).await
                            .map_err(|_| anyhow!("invalid private frame"))?;
                        if let Some(ack) = receipt {
                            timeout(IDLE, peer.send(Message::Pong(ack))).await??;
                        }
                        let Some(bytes) = bytes else { continue };
                        Message::Text(bytes.try_into()?)
                    }
                    Message::Ping(_) | Message::Pong(_) => {
                        timeout(IDLE, peer.flush()).await??;
                        continue;
                    }
                    event => event,
                };
                let close = event.is_close();
                timeout(IDLE, origin.send(event)).await??;
                if close {
                    let _ = timeout(IDLE, peer.flush()).await;
                    break;
                }
            }
            message = origin.next() => {
                let Some(message) = message else { break };
                let event = message?;
                if event.is_ping() || event.is_pong() {
                    timeout(IDLE, origin.flush()).await??;
                    continue;
                }
                let close = event.is_close();
                timeout(IDLE, peer.send(event)).await??;
                if close {
                    let _ = timeout(IDLE, origin.flush()).await;
                    break;
                }
            }
            _ = tokio::time::sleep(IDLE) => break,
        }
    }
    Ok(())
}
