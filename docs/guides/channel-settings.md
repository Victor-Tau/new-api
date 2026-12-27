# 渠道额外设置

渠道的附加参数以 JSON 保存在两个字段中，通常在控制台的渠道编辑页修改，也可以通过管理接口写入：

| 字段 | 对应结构 | 内容 |
| --- | --- | --- |
| `setting` | `ChannelSettings` | 请求处理、代理和插件绑定 |
| `settings` | `ChannelOtherSettings` | 各上游的专用参数和字段过滤 |

两个结构都定义在 [`relaykit/dto/channel_settings.go`](../../relaykit/dto/channel_settings.go)。

## `setting`

```json
{
  "force_format": true,
  "thinking_to_content": true,
  "proxy": "socks5://proxy.example:1080"
}
```

| 键 | 类型 | 说明 |
| --- | --- | --- |
| `force_format` | 布尔 | 将响应强制格式化为 OpenAI 格式 |
| `thinking_to_content` | 布尔 | 将 `reasoning_content` 转换为 `<think>` 标签并拼接到正文 |
| `proxy` | 字符串 | 上游请求使用的代理，见下文 |
| `pass_through_body_enabled` | 布尔 | 透传请求体。模型映射和强制服务等级仍然生效，参数覆盖和格式转换会跳过 |
| `system_prompt` | 字符串 | 渠道系统提示词 |
| `system_prompt_override` | 布尔 | 请求已有系统提示词时，是否仍加入渠道系统提示词 |
| `responses_websocket_enabled` | 布尔 | 允许使用 Responses WebSocket |
| `responses_websocket_required` | 布尔 | 只接受 Responses WebSocket；须同时开启上一项 |
| `http_protocol` | 字符串 | `auto`（默认）或 `http1` |
| `http2_connection_shards` | 整数 | HTTP/2 连接分片数，1–8；使用 `http1` 时忽略 |
| `tls_insecure_skip_verify` | 布尔 | 仅对该渠道跳过上游证书校验 |
| `no_charge_empty_failure` | 布尔 | 上游没有发送任何事件就结束流时，不收取费用 |
| `task_plugin_key` | 字符串 | 任务插件渠道绑定的插件 |
| `task_extend_plugin_keys` | 字符串数组 | New API 类型渠道扩展的任务插件 |
| `request_plugins` | 字符串数组 | 按执行顺序绑定的请求插件实例 |

### 代理地址

- 支持 `http`、`https`、`socks5` 和 `socks5h`。
- 必须包含协议和主机；路径只能为空或 `/`，不能带 query 或 fragment。
- SOCKS 代理未填写端口时使用 `1080`。

旧版本会忽略代理地址中的 path、query 和 fragment。为避免升级后中断已有渠道，运行时仍会剥离这些后缀，并对同一地址在每个进程中记录一次警告。数据库内容不会被改写；再次保存渠道时必须修正地址。

代理连接的 TCP 拨号超时为 30 秒，KeepAlive 为 30 秒，TLS 握手超时为 10 秒。未配置渠道代理的中转请求使用相同的值。

## `settings`

常用键：

| 键 | 说明 |
| --- | --- |
| `force_service_tier` | 强制设置上游的 `service_tier`，见下文 |
| `allow_service_tier` | 允许客户端传入的 `service_tier` 到达上游，默认过滤 |
| `allow_inference_geo`、`allow_speed` | 允许 Claude 的对应字段到达上游，默认过滤 |
| `allow_safety_identifier` | 允许 `safety_identifier` 到达上游，默认过滤 |
| `allow_include_obfuscation` | 允许 `stream_options.include_obfuscation` 到达上游，默认过滤 |
| `disable_store` | 过滤 `store` 字段，默认允许；过滤后 Codex 可能无法使用 |
| `tool_loss_policy` | 协议转换会丢失工具信息时的处理方式：`allow`（默认）、`safe` 或 `strict` |
| `upstream_model_update_check_enabled` | 定期检测上游模型变化 |
| `upstream_model_update_auto_sync_enabled` | 自动同步检测到的变化 |
| `advanced_custom` | 高级自定义渠道的路由配置 |
| `plugin_config`、`plugin_routes` | 任务插件渠道的插件参数和路由开关 |

其余键是特定上游的专用参数，含义见结构体注释。

### CPR 保护

在高级自定义渠道中，给原生 Responses、Chat Completions 或 Alpha Search 路由填写与入口路径相同的完整 HTTPS 地址，再按路由开启「CPR 保护」。开关默认关闭。仅在对端确实是 CPR 且能自行管理重试时启用。启用后禁止跳过全局或渠道证书校验、覆盖目标主机和动态改写上游路径。编辑器更换地址或转换器后会清除开关，保存前请确认新目的端。

以下片段位于 `settings.advanced_custom.advanced_routes` 内，保留原有鉴权、模型和透传策略。Chat 请把两处路径都改为 `/v1/chat/completions`，Alpha Search 则用 `/v1/alpha/search`。仅填写渠道基础地址并保留相对上游路径时，开关会置灰。

```json
{
  "incoming_path": "/v1/responses",
  "upstream_path": "https://gateway.example.invalid/v1/responses",
  "converter": "none",
  "cpr_transport": true
}
```

1. 先在隔离环境配置[外置 Nginx 反代](../../deploy/cpr-https.conf.example)。替换回环监听、域名、完整证书链和私钥路径、来源白名单及私网回源。证书 SAN 必须匹配上游域名，New API 运行环境需信任签发机构。按实际限额调整请求体上限与超时。新版 Nginx 可把 `listen … ssl http2` 改为 `listen … ssl` 和 `http2 on`。
2. 先验证 HTTPS，再开启保护。模板支持 HTTP/2、HTTP/1.1 回源复用、即时 SSE 和 WSS Upgrade。关闭代理重放、早期数据和缓冲。原生流式 Responses 会在客户端断开时取消拨号、上传或首部等待，无须开启此开关。更改渠道 TLS 校验策略后，已有 Responses WebSocket 必须重连。
3. 启用后，New API 对这条路由发起生成或搜索 POST 后不再换渠道重试。Alpha Search 沿用非流式 JSON 转发和原有的单次搜索计费。连接断开且交付不明时，先确认执行结果。429 和 503 的有效 `Retry-After`、`Retry-After-Ms` 会保留。Chat 保留流内错误，缺少 `[DONE]` 时不补成功标记。Responses 需要协议终态，仅收到 `[DONE]` 仍按中断处理。
4. 在管理员使用日志中点击「耗时」，在每次 HTTP 上游尝试中检查 CPR 请求 ID、上游请求 ID、出站正文大小、协议、复用、写出及首字节耗时。通过 `admin_info.timing.attempts[].gateway_request_id` 关联对端记录，本地请求 ID 单独保留。对端未返回标识时该字段缺省。正文大小来自最终请求的已知长度，写完不代表对端已收齐。这些诊断信息不包含请求正文。
5. 关闭开关会恢复原有重试和终态策略。可保留已验证的 HTTPS 地址。证书校验失败时先停用有问题的路由，检查证书和白名单，切勿降级明文或关闭校验。

原生 Responses WebSocket 每轮独立记录发送耗时、首帧、连接复用、消息字节数、是否携带上轮响应 ID 和实际协商的扩展。只有新建连接的轮次显示握手状态和建连耗时。消息大小不含帧头和 TLS 开销。携带上轮 ID 不能证明上游一定复用了历史。WS 不使用 HTTP Zstd，未协商压缩时会单独标注。

管理员可在耗时卡片查看本轮的模型响应 ID。受保护路由还会采集 CPR 返回的请求关联 ID。成功帧的 `x-request-id` 可能来自上游或网关，只有错误帧明确提供的 `x-gateway-request-id` 才标为 CPR 请求 ID。请求头覆盖中可按需要设置 `x-responsesapi-include-timing-metrics` 为字符串 `true`，保存后重新建立连接。能否获得引擎耗时和 API 开销取决于对端，本地推测值不会补入这两个字段。

### Zstd 请求压缩

进入「渠道管理 → 编辑高级自定义渠道 → 配置路由 → 路由转发」。先为至少一条原生 Responses 或 Chat Completions 路由开启「CPR 保护」，确认该渠道所有受保护的生成端点支持 Zstd 请求解压，再开启本渠道的「Zstd 请求压缩」。分别保存路由和渠道。移除最后一条符合条件的路由时，图形编辑器会关闭压缩。

以下为 ``settings.advanced_custom`` 示例，``cpr_zstd`` 与 ``advanced_routes`` 同级，默认关闭。两个请求都享有保护，只有 Responses 会尝试压缩。

```json
{
  "cpr_zstd": true,
  "advanced_routes": [
    {
      "incoming_path": "/v1/responses",
      "upstream_path": "https://gateway.example.invalid/v1/responses",
      "converter": "none",
      "cpr_transport": true
    },
    {
      "incoming_path": "/v1/alpha/search",
      "upstream_path": "https://gateway.example.invalid/v1/alpha/search",
      "converter": "none",
      "cpr_transport": true
    }
  ]
}
```

- **范围** 仅压缩上述受保护生成路由的 HTTP POST。Alpha Search 接收原始 JSON，WebSocket、未受保护的路由及响应体维持原行为。
- **条件** 最终可重读的 ``application/json`` 正文为 32 KiB 至 64 MiB（含边界），未指定 ``Content-Encoding``，且没有正文摘要头。使用 Zstd 级别 1。编码后若没有变小或超过 4 MiB 缓存上限，首发使用原文。开启前核对 CPR 的 ``responsesMaxDecompressedBodyBytes`` 至少为 64 MiB，并确保中间代理保留编码和正文。
- **验证** 在管理员使用日志中点击「耗时」查看出站编码、压缩前正文、出站正文和请求压缩耗时。编码为 ``zstd`` 时才实际采用压缩。对比同类请求的写出耗时、首字节、状态和终态。遇到解压失败、413、415 或延迟升高，先关闭渠道压缩，可继续保留保护。对端拒绝后不会自动改用原文重发。
- **回退版本** 回退到 v0.3.0 前关闭压缩并关闭 Alpha Search 的 CPR 保护，保存渠道。旧版校验会拒绝包含受保护搜索路由的整组配置。原有 Responses 和 Chat 的 CPR 保护可保留。

### 强制服务等级

```json
{
  "force_service_tier": {
    "value": "priority",
    "models": ["gpt-6-astra"],
    "billing": "paid"
  }
}
```

| 键 | 说明 |
| --- | --- |
| `value` | 必填，发送给上游的等级，最长 64 字节 |
| `models` | 渠道映射**之后**的上游模型名；省略或使用 `["*"]` 表示全部模型，不能是空数组 |
| `billing` | 必填。`free` 不加收费用，`paid` 按模型规则收费 |
