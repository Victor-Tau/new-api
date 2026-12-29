# 中转性能分析与 Rust 分词实测

**线上升级到 `v0.2.4` 后，20 对同类请求的网关前置处理耗时中位数从 210 ms 降至 98 ms，减少 53.3%。** 用户实际首字时间还缺少直接测量。要继续降低延迟，优先排查网关接手前的等待、上游首个有效输出和流式传输停顿。连接稳定性方面，优先处理同一渠道连续失败时的重复请求。

在两核、模拟上游的测试中，**64 KiB 的 GPT-4o 请求改用 Rust 分词后，网关处理耗时从 11.77 ms 降到 3.38 ms，减少 71.3%**。1 KiB 非流式请求的降幅为 9.3%。这些数据只反映网关开销，不含模型推理和外部网络等待。

| 观察到的现象 | 优先检查 |
| --- | --- |
| 升级后网关和 Nginx 总耗时上升 | [线上配对结果与计时口径](#线上版本对比)，区分等待响应头、流式传输和网关以外的耗时 |
| 日志显示首帧很快，用户仍在等文字 | [首字延迟与分段计时](#首字延迟与分段计时)，分开记录 SSE 或 WS 事件、可见推理、文字和工具调用 |
| 长上下文请求偶尔多等数秒 | [请求上传与上下文传输](#请求上传与上下文传输)，核对请求字节数、压缩和缓冲 |
| 连接中断或连续返回 503 | [连接稳定性与重试](#连接稳定性与重试)，核对流结束原因、渠道和尝试次数 |
| 长输入发往上游前等待较久 | [分词与估算](#rust-分词与估算实测)，确认构建是否启用 Rust |
| 短输入、长输出时 CPU 偏高 | [SSE 事件写入](#流式输出与事件写入)，按帧数对比编码和刷新成本 |
| 流结束后仍需等待 | [账务队列、连接池和客户端回压](#如何定位线上等待) |
| 图片和文件请求占用较多内存 | [请求体解析与复制](#大请求与计费表达式) |

## 线上版本对比

2026-12-25 16:38:45 UTC（北京时间 12 月 26 日 00:38:45），观察实例从 `v0.2.3` 切换至 `v0.2.4`（`2db11b39f`）。本次只读分析使用 Nginx 访问日志、容器时间戳、Gin 请求日志和 PostgreSQL 消费记录。分析进程限制在两个逻辑 CPU，未向线上发送测试请求。下文的部署配置和流量分布仅代表该实例在观察期间的情况。

### 升级前后的 20 对请求

按请求开始时间归属版本。升级后前 5 分钟有 22 条 `POST /v1/responses` 请求，其中 20 条在升级前 2 小时内找到可比样本。每条旧请求只使用一次。配对要求模型、渠道、流式模式、已记录的推理强度和服务等级一致。样本均免预扣、只尝试一次，并排除了上下文压缩请求（`compact`）。以新版请求为基准，输入 token 数相差不超过 10%，输出相差不超过 25%，缓存命中率相差不超过 1 个百分点。未记录的推理强度仍可能不同。

| 指标（P50） | v0.2.3 | v0.2.4 | 变化 |
| --- | ---: | ---: | ---: |
| 网关前置处理 | 210 ms | 98 ms | −53.3% |
| 前置处理记录至 Nginx 收到网关响应头（估算） | 1.85 s | 1.84 s | −0.4% |
| 网关首个 SSE 事件（`frt`） | 2.05 s | 1.93 s | −6.1% |
| Nginx 等待网关响应头 | 2.07 s | 1.95 s | −6.0% |
| 收到响应头至网关响应结束 | 7.16 s | 8.44 s | +17.8% |
| 网关请求总耗时 | 9.29 s | 11.19 s | +20.4% |
| Nginx 额外耗时 | 1.00 s | 1.81 s | +80.4% |
| Nginx 请求总耗时 | 11.23 s | 13.40 s | +19.3% |

各行按请求单独计算后取中位数，百分比使用未取整的结果。部分区间重叠，各行不能相加。20 对请求的前置处理全部缩短，逐对节省时间的中位数约 104 ms。只有 10 对的首个 SSE 事件更早到达。将旧版对照窗口分别改为 5、15、60 和 120 分钟，Nginx 总耗时中位数的变化分别为 −16.1%、−13.0%、+4.3% 和 +19.3%。**总耗时对样本选择敏感，现有数据无法把增长归因于版本升级。**

### 新版 57 条请求的延迟分布

截至 2026-12-25 16:49:46 UTC（北京时间 12 月 26 日 00:49:46），新版有 57 条已结束且能完整关联的流式请求，均来自同一模型和渠道。输入、输出和缓存命中率的中位数分别为 292,995 token、269 token 和 99.64%。全部返回 HTTP 200，流状态为 `ok`，响应状态为 `completed`，未记录重试。观察期约 11 分钟，无法据此推断长期可用性。

| 指标 | P50 | P95 |
| --- | ---: | ---: |
| Nginx 到本机网关的连接建立时间 | 0 ms | 1 ms |
| 网关前置处理 | 98 ms | 110 ms |
| 前置处理记录至 Nginx 收到网关响应头（估算） | 1.79 s | 3.87 s |
| 网关首个 SSE 事件 | 1.85 s | 3.96 s |
| Nginx 额外耗时 | 0.89 s | 5.69 s |
| 收到响应头至网关响应结束 | 7.58 s | 30.21 s |
| 网关请求总耗时 | 10.18 s | 32.04 s |
| Nginx 请求总耗时 | 12.60 s | 36.26 s |

逐请求计算占比后取中位数，前置处理占网关总耗时的 **0.78%**，响应头后的传输阶段占 **78.98%**。后者包含上游继续推理和生成、网络传输、网关转发、客户端回压及请求收尾。现有日志无法分离各项成本。

### 如何读这些时间

| 指标 | 计时范围与限制 |
| --- | --- |
| 网关前置处理 | 从生成请求 ID 到[免预扣判断日志](../../service/billing_session.go#L224)。包括请求解析、渠道选择、分词及计价等工作，无法单独代表 Rust 分词或全部转发前耗时。 |
| 网关首事件 | [消费日志中的 `frt`](../../service/log_info_generate.go#L120) 从[渠道选择后的计时点](../../middleware/distributor.go#L175)算至首个符合条件的 SSE 数据帧。 |
| 网关请求总耗时 | Gin 处理器持有请求的时间，包括等待上游、流式输出和收尾。 |
| Nginx 请求总耗时 | [`$request_time`](https://nginx.org/en/docs/http/ngx_http_log_module.html#log_format) 从读到客户端首批字节算至发送结束并写日志，不包含客户端发起请求前的准备或收到内容后的渲染。 |
| Nginx 额外耗时 | 逐请求计算 `$request_time - $upstream_response_time`。在本次单次代理请求中，主要涵盖转发前接收请求和网关响应结束后的下行收尾。 |
| 响应头后的传输阶段 | 逐请求计算 [`$upstream_response_time - $upstream_header_time`](https://nginx.org/en/docs/http/ngx_http_upstream_module.html#variables)。Nginx 的上游在此处指本机 new-api，模型服务在更后面。 |

网关与消费日志通过请求 ID 关联。Nginx 使用独立 ID，因此只保留方法、路径、状态一致，且满足两个时间条件的唯一匹配。容器记录的 Gin 结束时间与 Nginx 日志所记秒的中点相差不超过 530 ms，Nginx 上游耗时与 Gin 耗时相差小于 5 ms。P95 取排序后第 `ceil(0.95 × 样本数)` 个值。Nginx 结束时间只有秒级精度，涉及这一时间戳的估算保留区间。

## 首字延迟与分段计时

[Responses 转发路径](../../relay/channel/openai/relay_responses.go#L80)使用[默认首帧判断](../../relay/helper/stream_scanner.go)。`response.created`、`response.in_progress` 等事件可能早于首个非空 `response.output_text.delta`。工具调用也可能先于文字出现，甚至整次请求都没有文字。

结合 57 条请求的时间戳，估计从 Nginx 读到请求至收到网关响应头的 P50 为 **2.88～3.21 s**，P95 为 **7.15～7.65 s**。估算下界使用可确认发生在网关接手前的时间，上界将全部额外耗时计入响应头之前。用户看到首字还取决于有效内容何时生成、下行传输和渲染。

### v0.2.5 日志字段

自 v0.2.5 起，`/v1/`、`/v1beta/` 和 `/pg/` 下的 HTTP POST 请求从生成请求 ID 前的[入口中间件](../../middleware/request-id.go)开始计时。v0.3.1 及更早版本的 Responses WebSocket（WS）请求没有逐轮分段计时。历史字段 `frt` 和 `use_time` 沿用原有口径，旧日志无需回填。

<a id="v032-耗时明细"></a>

### v0.5.3 请求时间线

自 v0.5.4 起，个人用量日志列表、移动端卡片和 CSV 显示**首 SSE、首字和总耗时**。首 SSE 从 New API 收到请求算到收到首个有效 SSE 业务事件。首字从同一入口算到首次成功写出非空正文。若首个 SSE 在 1.41 秒到达、首次工具调用在 21.34 秒写出且全程没有正文，列表显示「首 SSE 1.41 秒」和总耗时，省略首字。

个人日志、按令牌查询和个人导出在[读取日志时](../../model/log_other.go)统一筛选耗时。`other.timing` 只保留实测的 `first_event_ms`（流式 SSE）、`first_text_ms`（流式正文）和 `elapsed_ms`。WebSocket 有正文时显示首字和总耗时。非流式请求仅显示总耗时。缺少实测数据时省略相应字段，实测零值保留。旧日志没有 `elapsed_ms` 时，使用顶层 `use_time` 秒数。个人视图不提供详细时间线，管理员切换到「仅自己」时同样适用。

管理员在「全部」视图点击**耗时**，可查看[请求时间线](../../web/src/features/usage-logs/components/dialogs/request-timeline.tsx)，再按需展开[查看详细耗时](../../web/src/features/usage-logs/components/dialogs/relay-timing-details.tsx)。WebSocket 的首个业务事件单独标为「首 WS」。时间线按事件发生顺序列出距入口的累计毫秒数。失败或中断时，结合错误码、`stream_status` 和尝试状态判断原因。总耗时只说明采集快照的时刻，HTTP 200 也可能伴随流中断。

[Responses WS](../../relay/responses_websocket.go) 自 v0.3.2 起逐轮计时。v0.5.3 将起点提前到 New API 读完本轮 `response.create` 的时刻，包含消息解析、调度、逐轮鉴权和限流，排除客户端握手、接收本轮消息所用时间和轮间空闲。复用连接时各轮有独立的请求 ID。上游新建连接的耗时计入触发建连的那一轮。

[消费和错误日志](../../service/log_info_generate.go)的 `other.timing` 保存生成该条日志时的快照。重试前的错误日志和最终消费日志可能有相同的请求 ID。开始新尝试时，事件汇总切换到本次尝试，所有累计时间保留此前的等待。[网关计时器](../../common/relay_timing.go)使用本地单调时钟，按毫秒保存到微秒精度。时间线在计算、排序后取整，保留实测的 `0 ms`，不足 1 ms 的正数显示为 `<1 ms`。缺失的测量值省略。

| 字段 | 计时范围 |
| --- | --- |
| `transport` | Responses WS 按轮标为 `ws`。旧日志和 HTTP 请求可省略。 |
| `elapsed_ms` | 入口至生成本条日志，包含此前重试。WS 终态消息可能仍待写回客户端。 |
| `first_event_ms` | 入口至收到首个业务事件，包含 `response.created`。排除 SSE 注释、空数据、`[DONE]`、心跳及已识别的元数据、限额更新和专项计时事件。 |
| `upstream_created_ms`、`first_event_is_created` | 入口至收到当前响应的 `response.created`。只有确认为首个业务事件时才标记并合并显示，不能仅凭取整后的时间相等判断。 |
| `upstream_in_progress_ms` | 入口至收到当前响应的独立 `response.in_progress`。表示网关已观察到处理状态，模型实际开始计算的时刻未知。 |
| `first_reasoning_ms` | 入口至首次成功写出非空推理文本或摘要。空增量、签名和加密内容不触发计时。 |
| `first_text_ms`、`first_tool_call_ms` | 入口至首次成功写出非空正文、有效工具调用标识或参数增量。只调用工具时首字留空。工具调用时间不包含之后的工具执行。 |
| `first_output_wait_ms` | 首个业务事件至首字和首次工具调用中较早出现的一项。缺少首事件或两种输出均未出现时留空。 |
| `stream_max_gap_ms`、`output_events` | 相邻正文或工具输出之间的最长间隔及有效输出事件数。少于两次输出时不记间隔。心跳、角色、独立推理字段和用量帧不重置间隔。 |

原生 Responses 的 SSE 数据和 WS 消息在读完时取时间，解析并核对响应 ID 后才保存首次有效的创建及处理中事件。排队、首字节、WS 预热、网关合成事件和创建时的 `status=in_progress` 均不会填入处理中时间。

例如，首个业务事件在 0.5 s 到达，首次工具调用在 2.1 s 写出，首字在 4.0 s 写出，**首输出等待为 1.6 s**。这段时间可能包含排队、输入处理、模型推理、网络传输和网关写入，无法直接推算模型内部思考时间。

旧日志缺少 `timing` 时，管理员在「全部」视图中可看到流式请求的正值 `frt`，按毫秒显示为「首响应（旧口径）」。首响应可能只计到元数据。缺少生命周期事件的历史日志默认省略相应节点。若已有 New API 实测创建时间，管理员界面还可读取可选的 `other.admin_info.timing.verified_cpr_interval`。仅在末次尝试序号和响应 ID 都与可信记录匹配且缺少实测处理中时间时，界面才可加上 `created_to_in_progress_ms` 并标记为估算。两端转发延迟可能不同。当前网关不生成该间隔，也不回查 CPR 日志。估算值不进入统计。

[性能页](../../pkg/perf_metrics/metrics.go)沿用原有采样口径。流式 TTFT 取 `RelayInfo.FirstResponseTime - RelayInfo.StartTime`，按样本求 `avg_ttft_ms`。TPS 的生成时长从同一首响应时间算至采样时刻，缺少首响应或生成时长非正时沿用请求延迟。时间线新增的事件不改变这两个指标。

[流式写入助手](../../relay/helper/common.go)按实际下发的 Responses、Chat Completions 和 Claude Messages 协议识别输出。显式转换为正文的推理内容按正文统计。非流式、原生 Gemini 或自定义直写路径可能只有部分字段。网关写出后仍有代理、客户端传输和渲染时间，用户实际首字仍须在客户端测量。

### 管理员分段计时

管理员开启敏感信息显示后，可在「查看详细耗时」检查 `other.admin_info.timing` 的网关和上游阶段。普通用户接口会移除 `admin_info`。各阶段的起点不同，区间存在重叠，不能直接相加。

| 字段 | 含义 |
| --- | --- |
| `request_encoding`、`content_length`、`request_body_bytes` | HTTP 入口编码、已知的 Content-Length、首次读取成功后保存的请求体字节数。入口编码与发往上游的编码分开记录。 |
| `request_body_read_ms`、`queue_ms` | 首次读入、流式解压和缓存请求体的耗时，以及发生准入排队时的等待。重复读取缓存不计入。 |
| `channel_select_ms`、`token_count_ms`、`settlement_ms` | 选渠或恢复绑定渠道的累计耗时、构造计数信息及估算耗时、同步结算和计数更新耗时。异步批量入账的后台等待不在其中。 |
| `attempt_count`、`attempts` | 上游尝试总次数及最近 8 次明细。HTTP 每次 `Client.Do` 算一次，传输层内部重试不单独计数。WS 在新建或复用上游连接发起本轮请求时记录。私有 WS 握手满载后改走直连时保留两次尝试。 |

保留的第 `i` 条记录（从 0 开始）对应原始序号 `attempt_count - attempts.length + i + 1`。每次上游尝试的 `start_ms` 从本次请求入口算起。将它与同次尝试的 HTTP `upstream_ttfb_ms` 或 WS `ws_first_frame_ms` 相加得到首字节或首帧的累计时间。例如 HTTP 首字节为 `235.090 + 562.287 = 797.377 ms`，显示为 `797 ms`。尝试中保存的 `upstream_created_ms` 和 `upstream_in_progress_ms` 已经从入口起算。

下表字段均位于 `attempts[]`。HTTP 依据[通用客户端](../../relay/channel/api_request.go)和 [HTTP 跟踪回调](https://pkg.go.dev/net/http/httptrace)测量，WS 依据[连接握手及每轮收发](../../common/relay_websocket_timing.go)测量。

| 字段 | HTTP | Responses WS |
| --- | --- | --- |
| `protocol`、`status` | 响应协议及 HTTP 状态 | `WS` 和本次握手状态。复用连接时省略握手状态。 |
| `upstream_conn_reused`、`upstream_connect_ms` | 是否复用、从尝试开始到取得连接，可能包括排队、DNS、TCP、TLS | 是否复用、新建连接的拨号及握手耗时。复用时省略建连耗时。 |
| `upstream_write_ms` | 从取得连接到写完请求。上游提前响应时可能缺失。 | 本轮 `response.create` 消息写入耗时。 |
| `upstream_ttfb_ms`、`ws_first_frame_ms` | 从尝试开始到收到首个响应字节 | 从尝试开始到读完本轮首条匹配的上游消息，可包含 `response.metadata`。 |
| `duration_ms` | 从尝试开始到收到响应头或出错 | 从尝试开始到首帧，首帧前失败时记录至失败。 |

### 传输与请求标识

- **传输**独立显示每次尝试的 `upload`，列表取最后一次尝试。类型 65 的 `upload.protocol` 区分 `cpr-http`、`cpr-ws`、`direct-http` 和 `direct-ws`，底层协议见 `attempt.protocol`。普通上传只显示已知协议和数据。`encoding` 记录实际编码及 `-zstd`、`-refill` 等后缀，`encode_ms` 记录编码用时。
- `original_bytes` 是网关改写后、传输编码前的正文长度。`encoded_bytes` 是出站载荷长度，含已计入的私有帧头，不含完整网络封装，无法据此确认对端收齐。HTTP 未命中后的完整补发单列为下一次尝试，WS 补发时本轮已累计两帧。直连 WS 的 `ws_compression` 仅说明协商结果，无法证明每帧实际压缩，未知长度留空。
- 节省比例为 `(1 − encoded_bytes / original_bytes) × 100%`，包含增量复用的收益。原始长度为零或任一长度未知时比例显示为「—」，负值表示载荷变大。`reused_bytes` 单独记录增量复用的原文字节。短载荷可能无需 Zstd。
- `fallback_reason` 记录直连或未使用增量的原因。结合 `upload.resource` 区分本地上传缓冲区满（`upload_buffer_busy`）、编码任务满（`encoder_busy`）和远端上传满（`remote_upload_busy`）。旧日志的 `encoder_busy` 没有资源标记，无法确定具体原因。直传成功和请求失败分开判断。
- **详情**顶部的「请求标识」集中展示 New API 请求 ID、入站会话 ID 和已有的上游请求 ID。开启敏感信息显示的管理员还可按尝试查看 HTTP 的 `gateway_request_id`（`X-Gateway-Request-Id`）和 `upstream_request_id`（`X-Request-Id`）。WS 错误事件可明确携带网关 ID，正常 `response.metadata` 中的 `x-request-id` 仅作为 WS 请求关联 ID，可能来自上游或网关。`response_id` 单独标识模型响应。
- WS 的 `ws_turn` 从 1 开始，`previous_response_id_present` 表示本轮是否携带续接 ID。确认实际写入须另查 `upstream_write_ms`。连接复用和携带 ID 均不能证明上游省略了多少历史内容。

### 上游性能与日志对照

[原生 Responses 计时](../../common/relay_response_timing.go)仅使用同一条 `response.completed` 的有效 `completed_at - created_at` 计算 `upstream_response_ms`，原始时间戳若只有秒级精度，转为毫秒后精度不变。上游提供 `responsesapi.websocket_timing` 时，可记录本响应的 `upstream_engine_ms` 与 `upstream_api_overhead_ms`。三项指标都保存在 `other.admin_info.timing`，采集到的字段会显示在「上游性能」区域。

专项计时仅接受当前响应期间匹配的指标。存在 `critical_path` 时，要求 `scope=response`、`coverage=complete` 且 `boundary_type=actionable_output_item_done`。引擎耗时取 `engine_wall_ms`，API 开销取 `responses_pre_inference_ms` 与 `responses_other_ms` 之和，缺少任一分项则省略 API 开销。没有 `critical_path` 时可读取上游直接提供的响应级指标。多轮累计值、其他响应的事件和本地计时均不能用来补齐缺失数据。

[HTTP 访问日志](../../middleware/logger.go)保留原有 `[GIN]` 行，另输出可按 `request_id` 关联的 `[RELAY]` JSON 行。用 `gateway_total_ms` 查看从入口到 Gin 处理完成的总耗时，结合 `http_status`、`response_bytes`、`attempt_count`、末次 `upstream_status`、`end_reason` 和 `response_status` 判断是否完整。未进入数据库错误日志的快速拒绝也能记录 `rejection`，包括排队满或超时、并发限制、CPU / 内存 / 磁盘保护和渠道选择失败。新增计时数据不含请求正文、生成文本、工具参数、地址或凭据。

用量日志列表和 CSV 优先显示 `elapsed_ms`。分析整个时段可导出筛选后的 CSV，按请求 ID 关联完成记录。管理员在「全部」视图开启敏感信息显示后导出的 CSV 还保留首次工具调用、首输出等待等明细。统计时应区分缺失值和零毫秒，并单独统计失败和中断。

如需和 Nginx 对齐，建议在现有访问日志中加入 `$msec`、`$request_length`、`$http_content_encoding` 及 `$upstream_http_x_oneapi_request_id`，后者对应网关返回的 `X-Oneapi-Request-Id`。请求长度包含请求行、请求头和请求体。仅在可信日志配置中以 JSON 转义写入需要的字段。此版本不更改 Nginx 配置。

## 请求上传与上下文传输

57 条请求中有 16 条（28.1%）的 Nginx 额外耗时超过 3 s。即使保留秒级时间戳误差，这 16 条请求各自至少约 2.79 s 发生在网关接手之前。高缓存命中率反映上游复用了输入 token，无法证明客户端省去了历史上下文的上传。

该实例的 Nginx 入口已启用 HTTP/2，这 57 条请求在入口日志中均为 HTTP/1.1。Nginx 到本机网关使用 HTTP/1.1 和 `keepalive 32`。API 路径已设置 `proxy_buffering off`、`proxy_cache off`，代理读写超时均为 600 s。请求体仍使用 [`proxy_request_buffering on` 默认行为](https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_request_buffering)，Nginx 收齐请求体后才转发。

建议按以下顺序逐项对照，每次只改变一个因素。

1. **先测客户端请求体压缩。** [解压中间件](../../middleware/gzip.go)支持 Zstd、Gzip 和 Brotli。优先对长 JSON 请求试用 Zstd，比较传输字节数、客户端压缩时间、网关解压开销和首字延迟。假设上传带宽为 2 Mbps，1 MB 请求仅传输数据就需约 4 s，若压缩至 300 KB 或 150 KB，理论时间分别为 1.2 s 和 0.6 s。v0.2.4 的日志缺少请求大小和压缩状态，示例仅说明量级。
2. **单独测试关闭请求缓冲。** 仅在 `/v1/responses` 的对照流量上试用 `proxy_request_buffering off`，保留现有响应缓冲、缓存及代理协议设置。[渠道分发](../../middleware/distributor.go#L332)仍需读取并验证完整 JSON。部分等待可能转入 Gin，需同时核对客户端首字、峰值内存和慢连接占用。开始转发请求体后，Nginx 无法再把该请求切换到另一台代理上游。
3. **减少重复上下文。** 对支持会话状态的上游，分别验证 `previous_response_id` 增量输入、WebSocket 长连接、会话固定路由和上下文压缩。连接复用本身不会减少请求字节。启用增量输入前应核对会话隔离、断线恢复、上下文一致性及用量结算。网关向上游发送压缩请求体也需先确认对端支持。

## 总耗时与渠道选择

新版样本按输出长度分组后，较长输出主要增加响应头后的等待。下表选取两个输出区间，其余 6 条请求介于两组之间。

| 输出规模 | 请求数 | 等待网关响应头 P50 | 响应头后耗时 P50 | Nginx 总耗时 P50 |
| --- | ---: | ---: | ---: | ---: |
| 少于 500 token | 41 | 1.85 s | 6.97 s | 10.68 s |
| 至少 1,000 token | 10 | 1.87 s | 26.41 s | 30.95 s |

按模型、渠道、推理强度、缓存命中率和输出长度分组，比较首个有效输出、每秒生成 token 数、最大停顿和完整率。结合上游链路的连接复用、请求写入、首字节与[网关慢写指标](#如何定位线上等待)，区分模型生成慢、网络抖动和下游回压。若提供低推理强度选项，应由用户选择。

本次新版样本集中在渠道 8，无法直接比较渠道优劣。有多个兼容上游时，可先保留会话亲和性，再在可选渠道中试算综合分。建议初始权重为首个有效输出延迟 35%、请求成功率 25%、输出速度 20%、流式完整率 15%、当前并发负载 5%。各项按同一模型的历史分布归一化，先离线核对换路对缓存命中率和失败率的影响。

网关侧可验证[同一 SSE 事件合并写入](#流式输出与事件写入)，保留逐事件刷新。模拟上游连续返回 1,024 帧时，每请求节省约 1.84 ms，高并发下的收益仍需验证。建议先优化传输和调度，再评估其他模块的 Rust 重构。

## 连接稳定性与重试

旧版运行期间，约 57 s 内有 20 个请求在渠道 8 累计记录 80 次 503，每个请求尝试 4 次。实例配置 `RetryTimes=3`，[重试循环](../../controller/relay.go#L229)允许首次请求后最多重试 3 次。另有一批 17 个 503 在网关侧快速返回，缺少明确的拒绝原因，需补充准入、资源保护和渠道选择的分类记录。

- **减少重复失败。** 对可重试错误限制同一故障渠道的尝试次数，设置总等待预算并加入带随机抖动的退避。连续失败后短暂熔断，优先选择兼容且能恢复会话的健康渠道，再用少量请求探测恢复。有效输出开始后禁止自动重放，避免重复内容和重复计费。
- **分开统计 HTTP 成功与流式完整。** 同时记录 HTTP 状态、流结束原因和最终响应状态。区分客户端主动取消、上游失败、空闲超时和写入失败。HTTP 200 可能伴随流中断。
- **试验 SSE 心跳。** [默认配置](../../setting/operation_setting/general_setting.go#L28)关闭心跳，间隔为 60 s。可在长推理和工具调用流量上测试每 15～20 s 发送一次 [SSE 注释心跳](../../relay/helper/common.go#L339)。首次写入会提交 HTTP 响应头，需验证此后上游失败时的错误传递和重试行为。心跳不能充当首字。
- **按阶段设置超时。** 观察实例的 `STREAMING_TIMEOUT` 为 300 s，Nginx 读写超时为 600 s，网关等待上游响应头的默认上限为 1,800 s。先按模型和渠道统计首字节及最长无数据间隔，再协调外层代理、网关和客户端的超时。保留现有流式空闲保护，避免对长生成统一缩短总时限。
- **先测连接复用。** [默认传输配置](../../common/init.go#L112)允许全局 500 个、每主机 100 个空闲连接，空闲超时 90 s。[HTTP 客户端](../../service/http_client.go#L96)尝试协商 HTTP/2，默认关闭 HTTP/2 空闲探测。可独立测试 Nginx 的 `proxy_socket_keepalive on`，观察失效连接和重连次数。上线后 16:40～16:50 UTC 宿主机 CPU 平均空闲率为 96.52%，16:50 内存使用率为 25.88%。目前没有连接池耗尽的证据。

## 实施顺序与验收目标

`v0.2.5` 先补齐网关计时和失败分类，后续按优先级分步验证。以下数值是优化目标，尚未通过线上对照验证。

1. 关联分段计时和失败原因，补充客户端首字采样。同步验证客户端请求压缩、同渠道重试限制和熔断。
2. 在兼容的客户端和上游中试用增量上下文、会话亲和与延迟调度。分别测试 SSE 心跳、Nginx 请求缓冲和连接保活。
3. 验证 SSE 单次写入对高并发和慢客户端的影响。根据剩余 CPU 热点决定是否扩大 Rust 使用范围。

| 验收指标 | v0.2.4 观察值 | 建议目标 |
| --- | ---: | ---: |
| 网关前置处理 P50 | 98 ms | < 80 ms |
| Nginx 额外耗时 P50 | 891 ms | < 300 ms |
| Nginx 额外耗时 P95 | 5,688 ms | < 1,500 ms |
| 网关首个 SSE 事件 P50 | 1,849 ms | < 1,500 ms |
| 客户端首个可见字符延迟 | 缺少测量 | 建立基线后降低 30% |
| 同等输出规模的请求总耗时 | 按输出长度分组 | 降低 15%～25% |
| 流式请求完整率 | 57/57 | 长期 ≥ 99.9% |

复测时固定模型、输入和输出规模、推理强度、缓存条件与客户端网络类型，同时报告样本数、P50、P95、失败率和流式完整率。若关闭请求缓冲后 Nginx 额外耗时下降，应以客户端首字和总耗时确认实际收益。失败、取消和未完成请求单列，避免只看成功样本。

## 测量范围

以下各节记录历史版本的模拟上游与独立基准，和上文生产流量分开统计。数据库名称对应当时的测量环境，当前版本仅支持 PostgreSQL。

初始基线为 new-api `v0.2.3`（`41efeb960`），Rust 改动见 `06cf9b066`。2026-12-25 的测量使用 Linux amd64、AMD EPYC 7B13、Go 1.26.12，绑定两个逻辑 CPU，设置 `GOMAXPROCS=2` 和 `GOMEMLIMIT=512MiB`。耗时和分配数据取三轮中位数，CPU 占比用 pprof 单独采样。调用栈包含子调用，各项占比不能相加。

单客户端通过 Gin 调用[渠道分发](../../middleware/distributor.go)和[中转入口](../../controller/relay.go)，使用合成用户上下文、内存渠道缓存和单连接内存 SQLite。模拟上游连续返回内容帧和完整用量，内存写入器接收响应。测试覆盖钱包预扣、分层计费、结算和消费日志，并核对返回内容、用量、金额及日志条数。测试未覆盖鉴权、Redis、任务插件和发布版 PGO。下文的 PostgreSQL 并发数据单独测量。

## Rust 分词与估算实测

两种构建使用同一工作树，输入为含中文注释的重复 Go 代码，按 UTF-8 字节计长。纯 Go 版关闭 cgo。Rust 版使用 Rust 1.93.1 编译静态库，通过 cgo 接入，启用 `tokenkit_rust,netgo,osusergo` 标签。两个版本按 Go、Rust、Rust、Go、Go、Rust 的顺序串行执行，每轮基准目标时长 450 ms，取三轮中位数。下表以本次配对测量为准。

| [文本计数](../../tokenkit/tokenkit_test.go) | 两版 token 数 | 纯 Go | Rust | 加速比 |
| --- | ---: | ---: | ---: | ---: |
| GPT-4o · 1 KiB | 239 | 155.0 μs | 27.6 μs | 5.62 倍 |
| GPT-4o · 64 KiB | 16,015 | 10.445 ms | 1.758 ms | 5.94 倍 |
| GPT-4 · 64 KiB | 16,486 | 7.794 ms | 1.660 ms | 4.69 倍 |
| Claude Sonnet 4.6 · 64 KiB | 23,546 | 0.968 ms | 0.119 ms | 8.16 倍 |
| Gemini 2.5 Pro · 64 KiB | 19,180 | 0.968 ms | 0.115 ms | 8.43 倍 |

| 本地 Chat 中转 | 纯 Go | Rust | 总耗时降幅 |
| --- | ---: | ---: | ---: |
| GPT-4o · 1 KiB 非流式 | 1.071 ms | 0.971 ms | 9.3% |
| GPT-4o · 64 KiB，64 帧 | 11.773 ms | 3.378 ms | 71.3% |
| Claude Sonnet 4.6 · 64 KiB，64 帧 | 2.514 ms | 1.632 ms | 35.1% |

GPT-4o 长请求发往模拟上游前的耗时从 10.692 ms 降至 2.569 ms。上表只计本地处理，实际首帧延迟还包括上游推理和网络等待。单独计数时 Rust 版的 Go 堆分配为零，Rust 的词表和 BPE 工作缓冲区依然占用原生内存。三组中转基准在同一进程内依次执行，每轮独立启动进程，峰值 RSS 中位数从 96,240 KiB 降到 90,480 KiB。

[实现和构建方式](../../tokenkit/README.md#rust-分词)保留纯 Go 回退。两套编码沿用原词表及 1,024 字节长片段切分规则。加权估算复用 Go 字符分类和原始权重并按原顺序累加。临时对照程序在项目文件和边界字符组合上验证了 195,286 次精确计数，另按五组权重验证了 493,645 次估算，覆盖全部有效 Unicode 码点，结果一致。长期保留的[回归用例](../../tokenkit/count_rust_test.go)检查两套编码、空白行、工具参数、长片段、无效 UTF-8 回退和取整前的累加值。

## 纯 Go 版本的瓶颈

下表是改动前独立采集的纯 Go 基线，适合比较输入长度和输出帧数的影响。累计分配指每次请求在 Go 堆上分配的总字节数，KB、MB 按十进制计。加速比使用上文的配对结果。

| 接口与模型 | 输入 | 内容帧 | 发往上游前 | 本地总耗时 | 累计分配 |
| --- | ---: | ---: | ---: | ---: | ---: |
| Chat · GPT-4o | 1 KiB | 非流式 | 0.53 ms | 1.09 ms | 179 KB |
| Chat · GPT-4o | 1 KiB | 64 | 0.52 ms | 1.28 ms | 233 KB |
| Chat · GPT-4o | 1 KiB | 1,024 | 0.56 ms | 3.54 ms | 864 KB |
| Responses · GPT-4o | 1 KiB | 1,024 | 0.51 ms | 4.97 ms | 1.25 MB |
| Chat · GPT-4o | 64 KiB | 64 | 11.67 ms | 12.99 ms | 5.11 MB |
| Responses · GPT-4o | 64 KiB | 64 | 11.29 ms | 12.48 ms | 5.19 MB |
| Chat · Claude Sonnet 4.6 | 64 KiB | 64 | 1.68 ms | 2.55 ms | 700 KB |

“发往上游前”从进入 Gin 到模拟上游收到调用为止。总耗时还包括测试请求构造、响应转发、结算和清理。Claude 行使用相同的 OpenAI 兼容 Chat 协议，以便比较模型名选择的计数路径。

默认开启 `CountToken`。[请求预扣](../../relay/request_billing.go#L24)在渠道重试循环之前调用[请求计数](../../service/token_counter.go#L59)。GPT 和 o 系列使用 tiktoken，Claude 和 Gemini 使用[字符类别加权估算](../../tokenkit/tokenkit.go#L149)。两条路径的精度目标不同，直接切换到估算会改变预扣依据。

单独测量预热后的 GPT-4o 分词时，输入从 16 KiB 增至 256 KiB，耗时从 2.53 ms 增至 39.28 ms，累计分配从 1.10 MB 增至 17.61 MB。

在 64 KiB GPT-4o Chat 请求中，[TokenKit](../../tokenkit/tokenizer.go#L27) 占进程 CPU 采样的 67.04%，占累计 Go 堆分配的 84.21%。其中 `regexp2.FindNextMatch` 占进程 CPU 的 45.15%，BPE 合并函数 `mergePairs` 占 6.55%。创建正则匹配对象的 `newMatch` 占累计分配的 63.02%。因此 Rust 实现同时处理预分词、词表查询和 BPE 合并。

## 流式输出与事件写入

在 1 KiB 输入、1,024 个内容帧的 Responses 场景中，分词仅占 CPU 的 2.71%，[writeStreamEvent](../../relay/helper/common.go#L278) 占 CPU 的 37.70%、累计分配的 49.46%。当前路径分别格式化并渲染 `event` 和 `data` 字段，再刷新响应。[Chat 路径](../../common/custom-event.go#L97)已经采用单次写入发送数据和分隔符。

用临时 Go overlay 做独立对照，A 为原实现，B 将同一事件的两个字段和分隔符拼成一块字节缓冲区，一次写出，仍然每个事件刷新。按 A、B、B、A、A、B 顺序运行，每组取三轮中位数。此组基线与上表独立测量。

| 指标 | A 原实现 | B 单次写入 | 降幅 |
| --- | ---: | ---: | ---: |
| 本地总耗时 | 5.25 ms | 3.41 ms | 35.1% |
| 模拟上游调用至末次刷新 | 4.07 ms | 2.31 ms | 43.3% |
| 累计分配 | 1,246,978 B | 779,261 B | 37.5% |
| 分配次数 | 22,885 | 8,533 | 62.7% |

该实验没有合入项目。正式改动前还需验证 Responses 与 Claude 共用路径的事件边界、换行转义、首帧时机、断流、慢客户端回压和用量结算。逐帧跨语言调用会增加固定开销，暂不建议将 SSE 整体移植到 Rust。

## 短请求与高并发收尾

本地 1 KiB 非流式 Chat 请求中，GORM 执行路径占 CPU 采样的 47.99%，含内存 SQLite 的工作。单独运行[复杂分层计费基准](../../service/tiered_settle_test.go#L1099)仅需 5.86 μs。优化时应区分价格计算和[账务写入](../../model/wallet_settlement.go)，分别观察[同步写入队列](../../model/synchronous_writes.go)与[消费日志](../../model/log.go#L104)。

下表取[中转并发对照数据](../../scripts/testdata/relay_p4_compare.csv)中优化组的结果，排除 `build=base` 的基线记录，每个场景取五轮中位数。测试使用两核、临时 PostgreSQL、Redis 热缓存和模拟上游。结算吞吐以处理器退出为终点，客户端 P99 以读完响应为终点。

| 历史场景 | 结算吞吐（笔/秒） | 短请求 P99 | SSE 请求 P99 |
| --- | ---: | ---: | ---: |
| 同账户 32 并发 | 1,005.98 | 45.01 ms | — |
| 分散账户 32 并发 | 764.44 | 65.63 ms | — |
| 有效订阅 8 并发 | 285.61 | 48.52 ms | — |
| 混合 40 并发 | 603.30 | 53.02 ms | 104.28 ms |

混合组每轮 400 笔，钱包预扣和补扣累计排队分别为 708 ms、707 ms，渠道统计和日志累计排队分别为 337 ms、236 ms，主库连接池累计等待中位数为零。这些时间是整轮请求的累计值。

[负载测试](../../scripts/README.md#中转负载测试)中，32 路流集中结束时，末次刷新至处理器退出的 P99 为 9.51 ms。慢读组同一指标仅 5.26 ms，单流最慢写入或刷新的 P99 却达到 848.70 ms。两类负载需要分别处理账务排队和客户端回压。

## 如何定位线上等待

根管理员可对同一实例的 [`GET /api/performance/stats`](../../controller/performance.go) 采样两次。下表中的字段均位于响应的 `data` 下。`Δ` 表示第二次读数减去第一次读数。分母为零时跳过，实例重启或累计值回退后重新采样。

| 排查位置 | 如何判断 |
| --- | --- |
| [请求准入](../../middleware/chat_admission.go) | 看 `chat_admission.waiting` 当前排队人数，以及 `rejected`、`timed_out`、`user_rejected`、`channel_rejected` 的增量 |
| [账务队列](../../model/synchronous_writes.go) | 分别看 `usage_writes` 中的 `wallet_token_reserves`、`wallet_token_settlements`、`channel` 和 `log`。每项平均排队时间为 `Δwait_us / Δitems`，每批平均写入时间为 `Δwrite_us / Δbatches`，单位为微秒 |
| 数据库连接池 | 对比 `usage_writes.main_pool` 和 `usage_writes.log_pool` 的 `wait_count`、`wait_us` 增量。若 `shared_pool=true`，只读主池 |
| [响应写入](../../relay/helper/stream_scanner.go) | 查看 `stream_writes` 中 `slow_writes` 和 `slow_flushes` 的增量。当前慢写阈值为 50 ms。慢写增加而账务排队平稳时，优先检查代理和客户端读取速度 |

## 大请求与计费表达式

[请求体微基准](../../common/body_storage_test.go#L197)中，1 MiB 图片 JSON 从已有内存请求体解码，普通模式耗时 214 μs、分配 1.06 MB，无复制模式耗时 24 μs、分配约 2.8 KB。8 MiB multipart 文件流解析耗时 20.79 ms、分配 4.24 MB，表单内存阈值为 1 MiB，临时目录使用 tmpfs。该结果不含网络下载和媒体转换。图片业务应先核对文件大小分布、重复读取与重新编码次数。

[缓存后的计费表达式](../../pkg/billingexpr/billingexpr_test.go#L1147)执行耗时 5.58 μs。现有数据支持保留 Go 实现，把优化重点放在分词、事件写入及账务排队。

## 复测仓库已有的微基准

将以下步骤推送到测试分支，仅在 [GitHub Actions](../deployment/local-development.md) 的 Linux 运行器上执行。文本计数基准见 [TokenKit 开发说明](../../tokenkit/README.md#开发)。中转分段计时和 SSE 对照使用临时程序，以下命令未包含这两项。

```bash
export GOWORK=off CGO_ENABLED=0 GIN_MODE=release GOMAXPROCS=2 GOMEMLIMIT=512MiB
taskset -c 0,1 go test -p=1 -mod=readonly -vet=off -run '^$' \
  -bench 'Benchmark(OaiStreamHandler|UnmarshalBodyReusableImageRequest|MultipartBodyStorage|TieredBilling_ComplexExpr|ExprRunCached)' \
  -benchtime=400ms -count=3 -benchmem \
  ./common ./relay/channel/openai ./service ./pkg/billingexpr
```
