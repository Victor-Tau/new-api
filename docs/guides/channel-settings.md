# 渠道额外设置

在平台站 `/platform/channels` 编辑渠道。下文的 `incoming_path` 指移除站点前缀后的协议路径，`upstream_path` 指上游地址。例如客户端请求 `/retail/v1/responses`，渠道按 `/v1/responses` 匹配。反向代理应将客户端完整路径传给 New API。

超级管理员保存渠道后，在编辑页核对**已保存**的上游地址。选择「配置凭据」，填写一条或多条密钥。自定义渠道的额外来源需要逐一允许。自建 HTTP 目标必须显式允许明文传输。完成二次验证后模型服务会检查渠道类型、目标和可用密钥数量。保存失败先刷新状态，确认其他管理员是否已更新渠道或凭据。

点击「检查连通性」会按测试模型或首个模型发起真实测试，可能产生上游费用。Midjourney、Midjourney Plus 和即梦仅检查目标是否应答。未发布渠道可使用刚确认的配置测试。若之后又修改了草稿，请重新核对地址和凭据。正式调用还需在「模型权限组」授权与关联渠道，核对定价，再发布并检查各服务回执。

更换凭据立即替代本渠道的原凭据。撤销后不再使用部署环境中的旧密钥，恢复调用须重新配置。紧急禁用会拒绝新方案和未执行的方案，已发出的请求仍需核账。恢复渠道不会解除运维单独设置的[本地禁用](../deployment/environment-variables.md#渠道和回执)。切换到其他地址前请准备匹配的新凭据，地址不匹配期间该渠道不可用。

企业复用渠道时，在「模型权限组」选择模型和关联渠道，再通过「定价矩阵」给企业发布合同。空渠道名单没有可用路由。选路仍受渠道状态、协议、模型、请求类型和 UA 限制。修改模型映射或上游配置后，须核对[锁价合同](../architecture/enterprise-multi-tenancy.md)是否覆盖新的计价变体。

升级时，先按[升级清单](../deployment/deployment.md#从-v111-升级)核对已有渠道和授权。类型 36、50、52、54、55、61 已停用。普通 New API 渠道仍使用类型 60。含旧绑定的配置不能用于路由，需重新核对模型、上游地址和凭据，再发布配置。

渠道的附加参数以 JSON 保存在两个字段中，可通过管理接口写入。

| 字段 | 对应结构 | 内容 |
| --- | --- | --- |
| `setting` | `ChannelSettings` | 请求处理、代理和请求过滤 |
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
| `http2_connection_shards` | 整数 | HTTP/2 连接分片数，范围 1–8，省略或填 0 时使用 1。使用 `http1` 时保存大于 1 的值会被拒绝 |
| `tls_insecure_skip_verify` | 布尔 | 仅对该渠道跳过上游证书校验 |
| `no_charge_empty_failure` | 布尔 | 上游没有发送任何事件就结束流时，不收取费用 |
| `request_types` | 字符串数组 | 允许的请求类型，可选 `sync`、`sse`、`websocket`。缺省或空数组允许渠道支持的所有类型 |
| `ua_filter_mode` | 字符串 | `allowlist` 为白名单，`denylist` 为黑名单。缺省或空字符串关闭过滤 |
| `ua_keywords` | 字符串数组 | 开启过滤时提供 1 至 64 个关键词，关闭时省略或传空数组 |

### 渠道请求过滤

在渠道编辑页的「请求与响应」中打开「请求处理」。所有渠道均可单独设置，默认不限。仅选择「流式（SSE）」后，普通同步和 WebSocket 请求会跳过该渠道。再选择 UA 白名单，分别输入 `Desktop` 和 `Studio` 两行，就只允许 UA 包含其中任意一词的流式请求。对应的 `setting` 内容如下。

```json
{
  "request_types": ["sse"],
  "ua_filter_mode": "allowlist",
  "ua_keywords": ["Desktop", "Studio"]
}
```

- 请求类型与 UA 规则须同时满足。每行一个关键词，去掉首尾空白后长度为 1 至 128 个字符，不能含控制字符。按字面子串匹配，忽略大小写。缺少 UA 或 UA 为空时，白名单拒绝，黑名单放行。关闭 UA 过滤并保存会清除关键词。UA 由客户端填写，仅适合分流。
- 以客户端发来的请求为准。Chat、Responses、Claude 等接口按 `stream: true` 判断，音频按 `stream_format: "sse"` 判断，Gemini 生成按 `:streamGenerateContent` 或 `alt=sse` 判断。单独设置 `Accept: text/event-stream` 无效。非流式的 HTTP 请求归入同步类型。重复或大小写不规范的流式标记无法匹配限定类型的渠道。
- Realtime 和 Responses WebSocket 使用 WebSocket 类型。每轮 Responses 请求都会用握手 UA 重新检查当前渠道规则。选中该类型仍需渠道支持对应协议，Responses WebSocket 还需开启原有开关。专属传输仅由类型 65 的 CPR 设置控制。
- 新请求先过滤再按优先级和权重选路。可重试时仅使用合格渠道。模型已配置但无可选渠道时，普通中转返回 503，指定的渠道不符合规则时返回 403。Codex 模型目录请求按同步类型筛选。管理端测试、后台健康检查和已有 Midjourney 任务的结果查询沿用原流程。
- 配置沿用现有 `setting` 字段和敏感设置权限。直接调用管理 API 更新时需保留其他设置。旧版本无法执行这些规则，回退前请先停用依赖过滤的渠道。

### 风险审计

超级管理员在平台管理菜单中打开「风险审计」（`/platform/risk-audit`）。系统默认没有规则。先添加仅记录规则，确认命中条件后再启用封禁。可从 `cyber-policy` 示例创建规则，渠道和 HTTP 状态留空表示不限。封禁时长按分钟填写，默认示例为 1440 分钟，0 表示永久。最多 100 条规则。

- 错误码忽略大小写，按完整值匹配。可限定触发渠道和改写前的 400–599 状态码。中继读取标准 HTTP 错误对象、OpenAI 兼容同步响应、SSE 错误事件和 Responses WebSocket 错误事件中的 `error.code`、`response.error.code` 或错误事件的 `code`，缺少时兼容错误类型。不匹配提示词、模型输出或错误描述。流内业务错误可能没有独立 HTTP 错误状态，建议只填错误码。
- 按页面顺序执行最先命中的已启用规则。首次调整前默认封禁优先，同一动作按创建顺序排列。拖动左侧手柄或使用上下箭头调整，点击「保存顺序」生效，之后新规则追加到末尾。若仅记录规则排在封禁规则前且同时匹配，只记录事件。
- 每条规则可填写最多 512 个字符的单行用户提示。系统返回匹配的上游错误时替换提示，后续被封禁的请求沿用触发封禁时的文案。留空使用默认提示。不要填写内部地址、凭据等敏感信息。
- 仅记录沿用原重试策略。封禁会停止当前请求的自动重试，同一 New API 用户的该入站会话在其他渠道也会被拦截，返回 `403 session_blocked`。已发出的并发请求不会撤回。无有效 ID 时只记缺失事件并停止重试，不会扩大到用户或令牌。该用户存在有效封禁时，冲突或格式错误的会话头返回 400。
- 这是按客户端提供的[会话标识](./api-endpoints.md#请求与会话标识)执行的规则。更换或省略 ID 的请求无法归入原会话。封禁在主库持久保存，独立于消费和错误日志开关。只允许单实例运行。停用、修改、删除规则不会解除已生效的封禁，可在「有效封禁」中手动解除。页面显示最近 100 条命中事件和分页的有效封禁，主库中的事件历史不会随普通日志清理。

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

其余键是特定上游的专用参数，含义见结构体注释。

### 独立 CPR 渠道

类型 65 默认提供原生 Responses、Chat Completions、Alpha Search、Responses WebSocket 和模型发现。该类型的 `http_protocol` 只能留空或设为 `auto`，`http2_connection_shards` 只能省略或填 0、1。类型 58 及其 CPR 保护继续可用。回退到不认识类型 65 的旧版本之前，先停用并移除新渠道的路由、自动测试和模型更新任务，排空连接，保留可恢复的配置备份。

1. 在隔离验证环境中准备两个不同的 HTTPS 域名、对应的私网地址和可信 TLS 1.3 证书。参考[服务端配置清单](../../deploy/cpr-profiles.example.json)设置 `CPR_TRANSFER_PROFILES_FILE`。示例的回环 IP 只用于同机验证。拨号地址必须是回环、私网或 CGNAT IP 加端口。证书按域名验证，服务不查询公网 DNS，不使用环境代理，也不跟随重定向。管理端不接收证书路径。用只读文件提供独立的信任链、客户端证书与私钥。每次请求重新匹配清单，内容变更后建立新连接池。文件缺失或更新不完整会拒绝请求。
2. 在渠道管理中新增 **Codex Proxy RS (CPR)**，填写清单键名（示例为 `lab`）、匹配的 `origin`、分组、模型及 CPR 客户端密钥。保留默认直连和关闭缓存。「高级自定义路由」预填 `/v1/responses`、`/v1/chat/completions`、`/v1/alpha/search` 和 `/v1/models`。修改并确认后，可按模型配置入口、转换器和同源路径。模型发现只使用模型列表路由，停用该路由后不再拉取。固定使用渠道的 Bearer 凭据，禁止切换到其他源站、配置代理、自定义请求头覆盖或跳过证书校验。变更受信目标时需提供替换密钥。
3. 可独立导出 [cpr-transfer](../../cpr-transfer/README.md) 在隔离运行器启动。双方的 `transfer_host`、客户端叶证书和 CA 必须配对。服务终点固定为同一隔离网络命名空间的回环 HTTP 或 WS 模拟 CPR。每个 profile 只绑定一个实例。传输健康检查通过管理接口 `GET /platform/api/channel/:id/cpr/health` 验证 mTLS 和能力，不调用模型。读取成功时 `success=true`，请用 `data.transport_status` 区分就绪（`ready`）、离线（`offline`）、配置异常（`invalid_profile`）和其他不可用情况（`unavailable`）。网关离线时仍返回本地统计。生成测试会实际回源，私有模式使用单次 FULL + NO_STORE 并报告路径，只能使用获准的合成目标。控制台按顺序测试类型 65 的模型。本地传输名额已满时，测试显示为未测试，不计入失败、批删或自动停用。
4. 私有 HTTP 支持接收器声明的 Responses、Chat Completions 和 Alpha Search 上游路径，搜索使用完整原文且不留存。其他自定义路径及旧网关未声明的搜索路径走同一源站的受保护直连。私有 WebSocket 只接收原生 `/v1/responses`，其他原生上游路径使用直连 WSS。渠道管理的能力检查不会发起模型请求。
5. 管理 API 的 `settings` 是 JSON 字符串，解码后可使用下面的配置。WS 入口另受 `setting.responses_websocket_enabled` 和 `responses_websocket_required` 控制。

```json
{
  "cpr": {
    "profile": "lab",
    "mode": "direct",
    "direct_zstd": true,
    "sample_permyriad": 0,
    "cache_requests": false,
    "on_unavailable": "reject",
    "sync_responses": false,
    "chat_json": false,
    "chat_sse": false,
    "multi_copy": false,
    "moved_images": false,
    "private_ws": false
  }
}
```

- **直连** 使用受保护的 HTTPS 或 WSS。类型 65 的直连 Zstd 默认启用，压后上限 16 MiB，无收益或编码槽繁忙时保持原文。类型 65 的直连和私有传输还会尝试对缺少重复片段的 Base64 数据块做熵编码。原有类型 58 保留原编码设置和 4 MiB 压后上限。
- **仅统计** 将模式设为 `observe`。启用授权后只保留短期摘要，业务仍直连一次。按会话设置万分比，0 不抽样，100 为 1%，10000 为全量。健康面板展示当前进程最近 15 分钟、全进程最多 8192 个样本中的该渠道数据。估算值按本轮直连编码比折算可压缩字面量，小于 32 KiB 按原文计，再加 148 字节。实际压缩比可能不同。发送前拒绝数（`preflight_rejected`）计入 HTTP 请求数和失败数，不计入已投递字节。生成测试也会记录，健康探测不计入请求数。字节对照仅计已完成且长度已知的请求，私有实发正文含补全帧，不含 TLS 和 HTTP 头。首输出为有首文字或首工具计时的样本均值。
- **私有传输** 将模式设为 `private`。新建渠道时主动选择私有传输，界面会预填 10000（全量），已保存渠道保留原有比例。默认处理抽样命中的原生流式 Responses，最终 JSON 必须可回读且不超过单次原文上限。私有协议没有最小正文限制，字面量达到 32 KiB 且压后更小时使用 Zstd。全量放量时，即使没有唯一 Session-Id 或 Conversation-Id，也会走私有 FULL + NO_STORE。小写和下划线别名同样纳入冲突检查。携带上轮响应 ID 和后台任务的请求仍通过私有协议完整传输，不留存快照。不支持的编码沿用直连。按用户、令牌、有效组、实际密钥、渠道、模型、路由、会话和实例代次隔离索引。共享令牌无法确认子租户身份时，禁用缓存。
- **单次原文上限** 在「Rust 网关管理 → 传输设置」中设置 1–64 MiB 的整数，默认 24 MiB，建议 32 MiB。旧网关先执行「同步更新」。非托管时可在发送端清单的对应 profile 和接收端 `transfer.json` 分别指定 `max_raw_mib`。私有 HTTP 和 WebSocket create 取发送端设置与接收端 `max_raw_bytes` 的较小值，按压缩和差量编码前的长度计算。超限的普通 HTTP 请求沿用直连，压缩载荷上限仍为 16 MiB。站点入口限制独立生效。
- **留存授权** 网关和渠道必须同时允许缓存。托管网关在[网关管理](../deployment/deployment.md#远程-rust-网关)中保存并同步两端配置，再开启渠道的 `cache_requests`。未托管时仍需同时启用清单 `allow_cache` 和接收端 `snapshot_bytes`。未授权时私有请求使用 FULL + NO_STORE。授权后美国端可短暂保留完整请求，包括图片、工具输出和代码。模型参数 `store=false` 不代表授予缓存许可。建议禁用调试输出、核心转储和交换分区，并检查日志和临时存储。撤权时关闭缓存并保存，按接收器说明清理快照。索引与快照不会持久化，释放内存不能保证物理擦除。
- **扩展选项** 同步 Responses、Chat JSON、Chat SSE 分别由 `sync_responses`、`chat_json`、`chat_sse` 控制，Chat 还需接收器支持。`multi_copy` 最多引用四段，需两端开启。`moved_images` 比对同一快照内的原始图片数据字符串，不解码重写。两项均需缓存。`private_ws` 需要接收器开启同名能力，使用独占 WSS 会话，保持逐轮鉴权及原生控制事件。允许缓存且接收器支持 `ws_delta` 时，同一连接同一模型的后续 create 可复用先前的上下文和工具结果。开启移动图片复用后，还能引用位置变化的原始图片字节。WS 不引用 HTTP 快照。关闭缓存或连接旧网关时使用 FULL + NO_STORE。小于 32 KiB 的 create 无需等待压缩。更大的 create 最多等待 250 毫秒获取编码许可。若超时返回本轮 503，超过单次原文上限返回本轮 413。两种情况都保留原连接，不发送本轮消息，不自动重试。
- **故障处理** 事前确认目标离线、本地准入不足或私有 WS 明确拒绝新会话时，`direct_mesh` 可以回到同一批准的直连端点。证书、身份或协议错误会拒绝交付。业务发送后，只有匹配当前事务的受信未回源 MISS 才能补全一次。普通 409、超时和交付不明不会重放。
- **资源限制** 类型 65 的私有 HTTP、仅统计扫描及直连压缩共用进程内两个上传缓冲名额，和私有 WS 共用一个编码名额。HTTP 首次准入合计最多等待 50 ms，受请求取消和超时约束。小于 32 KiB 的请求及私有 Alpha Search 不申请编码名额。直连压缩只在符合条件时立即尝试一次。私有 HTTP 在响应头到达或请求失败，且传输层结束读取后释放名额，无需等待 SSE 结束。

#### 传输资源与版本兼容

| 诊断码 | 产生位置 | 类型 65 的处理 |
| --- | --- | --- |
| `upload_buffer_busy` | New API 上传缓冲区满 | 私有 HTTP 在 `direct_mesh` 下直传一次，`reject` 和手动测试返回 503 |
| `encoder_busy` | New API 编码任务满 | 初次私有 HTTP 同上。直连无法压缩时保留原文。旧日志缺少 `upload.resource` 时无法确定繁忙类型 |
| `remote_upload_busy` | 私有端 HTTP/2 两个上传名额均占用，等待 50 ms 仍未释放 | 仅识别受信私有端的空 503 拒绝响应，返回 503，不改走直连 |
| `ws_session_busy` | 私有端在拨号和升级前拒绝新 WS 会话 | 仅在明确拒绝、未发业务帧、无需续接、请求仍有效且受信配置复核通过时，`direct_mesh` 可直连一次。其余情况拒绝本轮。下游已升级时通过 WS 错误事件返回 |
| `cache_busy` / `cache_miss` | 本地索引不可写 / 私有端缺失指定基线 | 前者使用完整请求。后者仅在确认未回源、租约、配置与期限有效后补全一次。HTTP 补全可再等 50 ms 获取编码名额，超时且帧长允许时发送未压缩 FULL |

默认单次原文上限为 24 MiB 时，New API 的两个 HTTP 名额最多保留 48 MiB 私有原文和 32 MiB 编码载荷。保守计入两次并发补全与未释放的首批压缩载荷重叠，再预留 32 MiB，合计 112 MiB 有效正文。单次原文上限改为 32 或 64 MiB 时，这一估算分别为 128 或 192 MiB。直连编码共享上述名额。另需为单个编码工作区、缓冲扩容、垃圾回收、最多 192 个摘要索引、WS 每轮消息及站点入口读体和解析留出内存。此估算只覆盖 HTTP 载荷。私有端两路 HTTP 各按单次原文上限的两倍预留收包与还原空间，另计解码工作区、WS 和最多 128 MiB 授权快照。配置见 [cpr-transfer](../../cpr-transfer/README.md)。

管理接口 `GET /platform/api/channel/:id/cpr/health` 的 `data.direct_by_reason` 使用渠道最近 15 分钟的样本。`data.process_resources` 为进程级数据，`upload_buffer` 和 `encoder` 各有上限、当前值、峰值、申请成功、繁忙、取消和累计等待及持有微秒数。另有 `remote_upload_busy` 和 `ws` 下的私有拒绝、直连成功与失败数。私有端通过 mTLS `GET /metrics` 查看资源占用与拒绝。进程重启后计数重置。

| New API | 私有端 | 满载时的行为 |
| --- | --- | --- |
| v0.5.2 | v0.5.3 | 不识别新控制码，按失败处理，不触发新的 WS 直连逻辑 |
| v0.5.3 | v0.5.2 | 遇到静默断开、普通 503 或旧 `busy` 不推断容量原因，不重放 |
| v0.5.3 | v0.5.3 | 按上表区分本地与远端容量，保留原有路由、抽样、测试和未送达校验 |

建议先升级私有端。需要回退时按以下顺序操作。

1. 将抽样比例改为 0 或切回 `direct`，停止新的私有投递。等待已发 HTTP 流结束，排空长连接。
2. 恢复旧版私有端配置，去掉旧版不支持的 `ws_sessions`、`h2_connections` 和 `connections` 后再启动旧版本。若需回退 New API，请使用此前保留的受信镜像和配置，无需改写历史日志。
3. 确认传输健康检查返回 `ready`，以合成请求测试 HTTP 及重新建立的 WS 连接后，再按原计划恢复抽样。

#### 选择性透传请求头

在渠道的 CPR 传输设置中按需勾选，默认全部关闭。直连、仅统计和私有传输均适用。只给实际业务 HTTP 请求及 WebSocket 握手添加选中的请求头，管理端测试和模型发现不使用操作员的会话头。修改后已有 WebSocket 需重新连接。此设置与请求体透传、UA 过滤和短时请求缓存分别生效。

| `settings.cpr.forward_headers` 可选值 | CPR 收到的内容与用途 |
|---|---|
| `session-id` | 发为 `Session-Id`，也接受客户端的 `session_id`。用于识别 Codex 会话。两个值不一致时跳过该头 |
| `thread-id` | `Thread-Id`，配合会话标识区分主线程和派生线程 |
| `x-session-id` | `X-Session-Id`，OpenAI Chat 和 Responses 缺少原生会话身份时的首选提示 |
| `x-conversation-id` | `X-Conversation-Id`，缺少以上会话身份及首选提示时使用 |
| `user-agent` | `User-Agent`，用于识别客户端软件，单独发送不能建立会话亲和 |

例如，客户端发送 Codex 会话头且需要识别客户端时，在 `cpr` 内配置 `"forward_headers": ["session-id", "user-agent"]`。客户端使用 `X-Session-Id` 时须单独选择该头。CPR 的账号亲和策略、正文会话元数据、请求前缀和账号可用性都会影响复用效果。

请使用独立的业务标识。同一 CPR 客户端密钥下，不同用户的标识应避免重复，切勿填写登录凭据或个人信息。标识限 256 字节可见 ASCII，不能含空白或逗号。UA 限 1024 字节可打印 ASCII。空值、重复值和由 `Connection` 指定的逐跳头会被跳过。仅支持表中五个小写配置值，不支持通配符。回退到 v0.5.0 前请取消所有勾选并保存，调用管理 API 时需移除 `forward_headers` 字段。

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
