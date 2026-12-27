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

在高级自定义渠道中，给原生 Responses 或 Chat Completions 路由填写与入口路径相同的完整 HTTPS 地址，再按路由开启「CPR 保护」。开关默认关闭。仅在对端确实是 CPR 且能自行管理重试时启用。启用后禁止跳过全局或渠道证书校验、覆盖目标主机和动态改写上游路径。编辑器更换地址或转换器后会清除开关，保存前请确认新目的端。

以下片段位于 `settings.advanced_custom.advanced_routes` 内，保留原有鉴权、模型和透传策略。Chat 请把两处路径都改为 `/v1/chat/completions`。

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
3. 启用后，New API 对这条路由发起生成 POST 后不再换渠道重试。连接断开且交付不明时，先确认执行结果。429 和 503 的有效 `Retry-After`、`Retry-After-Ms` 会保留。Chat 保留流内错误，缺少 `[DONE]` 时不补成功标记。Responses 需要协议终态，仅收到 `[DONE]` 仍按中断处理。
4. 在管理员用量日志的每次上游尝试中检查 CPR 请求 ID、上游请求 ID、出站正文大小、协议、复用、写出及首字节耗时。通过 `admin_info.timing.attempts[].gateway_request_id` 关联对端记录，本地请求 ID 单独保留。对端未返回标识时该字段缺省。正文大小来自最终请求的已知长度，写完不代表对端已收齐。本版本不增加请求压缩或正文日志。
5. 关闭开关会恢复原有重试和终态策略。可保留已验证的 HTTPS 地址。证书校验失败时先停用有问题的路由，检查证书和白名单，切勿降级明文或关闭校验。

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
