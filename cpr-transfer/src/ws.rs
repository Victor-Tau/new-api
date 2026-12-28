//! A successful mTLS upgrade owns exactly one native CPR connection.
//! There is no pooling or reconnect on this path, and no message is replayed.
use crate::{
    gateway::{Gateway, IDLE, authorize, clean, single},
    state::random_id,
    wire::{HEADER, MAX_RAW},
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
use std::{convert::Infallible, sync::Arc, time::Duration};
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
type Handshake = Response<Full<Bytes>>;

fn limits() -> WebSocketConfig {
    let mut cfg = WebSocketConfig::default();
    cfg.max_message_size = Some(MAX_RAW + HEADER);
    cfg.max_frame_size = cfg.max_message_size;
    cfg.write_buffer_size = 32 << 10;
    cfg.max_write_buffer_size = MAX_RAW + (128 << 10);
    cfg
}

async fn handshake(
    req: Request<Incoming>,
    api: Arc<Gateway>,
    tx: mpsc::Sender<(Socket, HeaderMap)>,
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
    ensure!(key.len() == 24 && key.ends_with("=="), "invalid key");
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
    let (origin, response) = match client_async_with_config(target, tcp, Some(limits())).await {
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
    tx.try_send((origin, business))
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
    let parts = timeout(
        Duration::from_secs(5),
        http1::Builder::new()
            .max_buf_size(32768)
            .keep_alive(false)
            .serve_connection(TokioIo::new(tls), handler)
            .without_shutdown(),
    )
    .await??;
    let (mut origin, headers) = rx.try_recv()?;
    let mut peer = WebSocketStream::from_partially_read(
        parts.io.into_inner(),
        parts.read_buf.to_vec(),
        Role::Server,
        Some(limits()),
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
