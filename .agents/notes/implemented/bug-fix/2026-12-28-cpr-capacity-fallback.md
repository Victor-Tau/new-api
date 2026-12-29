# Agent Note: CPR 私有握手发出后，只对明确的会话满载拒绝尝试直连

Status: implemented

## Problem

类型 65 的私有网关可能耗尽 WebSocket 会话名额，也可能只占满 HTTP 上传名额。`e5d0a5605` 复现了握手静默断开和上传拒绝原因缺失。仅凭连接中断或状态码无法判断对端是否已接收业务请求。重复发送可能产生第二次生成。

## Decision

[Rust 网关](../../../../cpr-transfer/src/ws.rs)验证握手后申请会话名额。满载时在连接上游前返回空的 HTTP/1.1 503，标明 `rejected` 和 `ws_session_busy`。[WSBusyResponse](../../../../internal/cprtransfer/ws_capacity.go) 要求本次使用私有传输，并严格核对响应协议、长度和控制头。

发起握手前，[WebSocket](../../../../internal/cprtransfer/profile.go) 在能力检查确认私有端离线且允许回退时可直接选择源端点。

私有握手发出后，[dialCPRWebSocket](../../../../relay/channel/cpr_websocket.go) 仅在握手被明确拒绝、策略允许 `direct_mesh`、尚未写入业务帧且没有续接 ID 时考虑直连。`allowDirectWS` 还排除连接复用和渠道测试，重新检查同一渠道、密钥、过滤条件和配置代次。通过后只向获准的直连端点再握手一次。

[HTTP 上传名额](../../../../cpr-transfer/src/gateway.rs)耗尽时，网关等待最多 50 毫秒并以 `remote_upload_busy` 标识拒绝。[HTTP 请求处理](../../../../relay/channel/api_request.go)返回容量错误，不对这次上传改走直连。

## Alternatives considered

- 在读取握手前抢占会话名额，能尽早释放超额连接。但静默关闭让发送端无法区分满载、网络故障与协议错误，缺少允许回退的明确证据。
- HTTP 上传和其他忙碌状态共用 `busy`，控制响应少一种，接收端也无需区分资源。但调用方无法归因到上传名额，无法分别统计和处理两类拒绝。两项旧实现可查 `git show 16460c847 -- cpr-transfer/src`。

## Consequences

企业切换渠道前还要通过[模型组授权](../architecture/2026-12-29-contract-pricing.md)。

满载的新会话可在发送业务帧前恢复，日志保留私有握手和直连握手两次尝试。代价是重新读取渠道配置和额外建连。旧网关静默断开、信号含糊或需要续接会话时，调用仍可能失败，不能凭普通 503 推断可以重发。

## Verification

- [隔离测试](../../../../cpr-transfer/tests/isolated.rs)区分两类满载响应。[传输测试](../../../../internal/cprtransfer/transfer_test.go)的 `TestCPRWSRequiresUnambiguousPrivateCapacityResponse` 检查缺失、冲突和错误类型的信号，`TestCPRPrivateCapacityRejectDoesNotReplayOrTrip` 核对 HTTP 拒绝后没有重放。
- [TestCPRChannelWSS](../../../../controller/responses_websocket_test.go) 核对私有 503 与直连尝试的顺序、协议和回退原因。客户端分支见 `1413690e6`。
