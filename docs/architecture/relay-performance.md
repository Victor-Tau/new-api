# 中转计时与性能排查

先确认请求来自个人站还是企业站，再用请求 ID 关联原站日志和反向代理记录。两站分别授权、预留和结算，共享模型服务负责连接上游。对比同一模型、相近的输入输出规模和相同的传输方式，分别统计成功、失败和中断请求。

平台「请求日志」默认合并获准查看的来源，管理员没有「仅自己」视图。可用 `GET /platform/api/log/` 的 `source=retail` 或 `source=enterprise` 单独查询。企业同名用户还需核对 `organization_id`。部分来源不可用时，列表和统计通过 `unavailable_sources` 提示缺失，导出要求所选来源全部可用。企业消费日志按流水投递，金额以[原站账本](../deployment/deployment.md#请求日志)为准。

| 现象 | 优先检查 |
| --- | --- |
| 首个事件很快，正文迟迟不出现 | [首字延迟与分段计时](#首字延迟与分段计时)，区分首事件、工具调用和正文 |
| 大请求在到达网关前等待 | [请求上传](#请求上传与上下文传输)，检查压缩、代理缓冲与字节数 |
| 请求中断或返回 503 | [传输与请求标识](#传输与请求标识)，检查拒绝原因与上游尝试 |
| 长输入在转发前等待 | [管理员分段计时](#管理员分段计时)中的读入、排队、选渠和分词耗时 |
| 流结束后仍需等待 | [线上排查](#如何定位线上等待)，对比账务队列、连接池与客户端回压 |

## 首字延迟与分段计时

[Responses 转发路径](../../relay/channel/openai/relay_responses.go)使用[默认首帧判断](../../relay/helper/stream_scanner.go)。`response.created`、`response.in_progress` 等事件可能早于首个非空 `response.output_text.delta`。工具调用也可能先于文字出现，甚至整次请求都没有文字。

HTTP POST 在站点分发后的内部路径 `/v1/`、`/v1beta/` 和 `/pg/` 下，从[入口中间件](../../middleware/request-id.go)生成请求 ID 之前开始计时。网关无法测量客户端开始上传至代理转发请求之间的等待。

<a id="v032-耗时明细"></a>
<a id="v053-请求时间线"></a>

### 请求时间线

个人用量日志列表、移动端卡片和 CSV 显示**首 SSE、首字和总耗时**。首 SSE 从 New API 收到请求算到收到首个有效 SSE 业务事件。首字从同一入口算到首次成功写出非空正文。若首个 SSE 在 1.41 秒到达、首次工具调用在 21.34 秒写出且全程没有正文，列表显示「首 SSE 1.41 秒」和总耗时，省略首字。

个人日志、按令牌查询和个人导出在[读取日志时](../../model/log_other.go)统一筛选耗时。`other.timing` 只保留实测的 `first_event_ms`（流式 SSE）、`first_text_ms`（流式正文）和 `elapsed_ms`。WebSocket 有正文时显示首字和总耗时。非流式请求仅显示总耗时。缺少实测数据时省略相应字段，实测零值保留。日志没有 `elapsed_ms` 时，使用顶层 `use_time` 秒数。个人视图不提供详细时间线。

管理员在「请求日志」点击**耗时**，可查看[请求时间线](../../web/src/features/usage-logs/components/dialogs/request-timeline.tsx)，再按需展开[查看详细耗时](../../web/src/features/usage-logs/components/dialogs/relay-timing-details.tsx)。WebSocket 的首个业务事件单独标为「首 WS」。时间线按事件发生顺序列出距入口的累计毫秒数。失败或中断时，结合错误码、`stream_status` 和尝试状态判断原因。总耗时只说明采集快照的时刻，HTTP 200 也可能伴随流中断。

[Responses WS](../../relay/responses_websocket.go) 逐轮计时，起点是 New API 读完本轮 `response.create` 的时刻，包含消息解析、调度、逐轮鉴权和限流，排除客户端握手、接收本轮消息所用时间和轮间空闲。复用连接时各轮有独立的请求 ID。上游新建连接的耗时计入触发建连的那一轮。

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

日志缺少 `timing` 时，管理员可看到流式请求的正值 `frt`，按毫秒显示为「首响应（旧口径）」。首响应可能只计到元数据。缺少生命周期事件的历史日志默认省略相应节点。若已有 New API 实测创建时间，管理员界面还可读取可选的 `other.admin_info.timing.verified_cpr_interval`。仅在末次尝试序号和响应 ID 都与可信记录匹配且缺少实测处理中时间时，界面才可加上 `created_to_in_progress_ms` 并标记为估算。两端转发延迟可能不同。当前网关不生成该间隔，也不回查 CPR 日志。估算值不进入统计。

[性能页](../../pkg/perf_metrics/metrics.go)沿用原有采样口径。流式 TTFT 取 `RelayInfo.FirstResponseTime - RelayInfo.StartTime`，按样本求 `avg_ttft_ms`。TPS 的生成时长从同一首响应时间算至采样时刻，缺少首响应或生成时长非正时沿用请求延迟。时间线新增的事件不改变这两个指标。

[流式写入助手](../../relay/helper/common.go)按实际下发的 Responses、Chat Completions 和 Claude Messages 协议识别输出。显式转换为正文的推理内容按正文统计。非流式、原生 Gemini 或自定义直写路径可能只有部分字段。网关写出后仍有代理、客户端传输和渲染时间，用户实际首字仍须在客户端测量。

### 管理员分段计时

管理员开启敏感信息显示后，可在「查看详细耗时」检查 `other.admin_info.timing` 的网关和上游阶段。普通用户接口会移除 `admin_info`。各阶段的起点不同，区间存在重叠，不能直接相加。

原站记录本站可观测的阶段。[共享执行回执](../../internal/sharedrelay/protocol.go)只携带关联标识、执行结果、状态码和用量。模型服务的上游连接、首字节和传输明细可能缺失。企业流水投递和个人站补写的消费日志也可能没有时间线。缺少 `attempts` 或本站 `attempt_count` 为零时，仍需核对执行回执。

| 字段 | 含义 |
| --- | --- |
| `request_encoding`、`content_length`、`request_body_bytes` | HTTP 入口编码、已知的 Content-Length、首次读取成功后保存的请求体字节数。入口编码与发往上游的编码分开记录。 |
| `request_body_read_ms`、`queue_ms` | 首次读入、流式解压和缓存请求体的耗时，以及发生准入排队时的等待。重复读取缓存不计入。 |
| `channel_select_ms`、`token_count_ms`、`settlement_ms` | 选渠或恢复绑定渠道的累计耗时、构造计数信息及估算耗时、同步结算和计数更新耗时。后台回执核对耗时另计。 |
| `attempt_count`、`attempts` | 当前进程记录的尝试次数及最近 8 次明细。带计时的 HTTP 每次 `Client.Do` 算一次，传输层内部重试不单独计数。WS 在新建或复用连接发起本轮请求时记录。原站到共享服务的握手也可能计入。 |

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

用量日志列表和 CSV 优先显示 `elapsed_ms`。分析整个时段可导出筛选后的 CSV，按来源和请求 ID 关联完成记录。管理员开启敏感信息显示后导出的 CSV 还保留首次工具调用、首输出等待等明细。统计时应区分缺失值和零毫秒，并单独统计失败和中断。

如需和 Nginx 对齐，建议在现有访问日志中加入 `$msec`、`$request_length`、`$http_content_encoding` 及 `$upstream_http_x_oneapi_request_id`，后者对应网关返回的 `X-Oneapi-Request-Id`。请求长度包含请求行、请求头和请求体。仅在可信日志配置中以 JSON 转义写入需要的字段。

## 请求上传与上下文传输

上游缓存命中率只能反映输入复用情况。检查上传耗时时，请分别核对客户端到代理、代理到原站、原站到共享模型服务、模型服务到上游这四段的请求体。

1. 对照 Nginx 的 `$request_time` 和 `$upstream_response_time`。仅有一次代理尝试时，差值还包括响应收尾时间，不能全部归入上传。开启请求缓冲时，Nginx 收齐正文后才转发。关闭缓冲会改变等待发生的位置，也会限制代理切换上游的能力。
2. [解压中间件](../../middleware/gzip.go)支持 Zstd、Gzip 和 Brotli。对长 JSON 请求，同时比较入口编码、传输字节数、网关读入和解压耗时，以及客户端测得的首字时间。
3. 连接复用只省去部分建连开销。使用 `previous_response_id` 时，核对每轮实际发送的上下文、会话路由和断线后的恢复结果。

## 连接稳定性与重试

- 先用 `[RELAY]` 中的 `rejection` 检查准入、资源保护和选渠。若已发起上游请求，按 `attempts` 查看各次状态、建连、写入和首字节。类型 65 的交付与回退条件见[渠道设置](../guides/channel-settings.md#独立-cpr-渠道)。
- 共享 Relay 每个站点最多同时执行 32 个请求，每个业务域最多 128 个。HTTP、WebSocket 建连与活动轮次、个人站 Midjourney 提交共用名额。WebSocket 等待首轮提交或下一轮时释放名额。
- 对流式请求同时核对 HTTP 状态、流结束原因和响应终态。分开排查客户端取消、上游失败、空闲超时与写入失败。根据最长无数据间隔核对客户端、代理和网关超时，参见[反向代理](../deployment/deployment.md#反向代理)。
- 结果不明时，按请求 ID 在原站核对 [HTTP/SSE 尝试](../../model/shared_relay.go)或 [Midjourney 预留](../../model/midjourney.go)。保留预留及未确认回执，避免直接重发、退款或清理回执目录。旧版通用任务回执保留在原目录，按[升级清单](../deployment/deployment.md#从-v111-升级)人工核对。

## 如何定位线上等待

超级管理员调用 [`GET /platform/api/performance/stats`](../../controller/performance.go) 只能看到平台进程的本地数据。排查客户请求时，分别核对原站和模型服务的日志与监控。下表说明各进程本地指标的含义。对同一实例采样两次，`Δ` 表示第二次读数减去第一次读数。分母为零时跳过，实例重启或累计值回退后重新采样。

| 排查位置 | 如何判断 |
| --- | --- |
| [请求准入](../../middleware/chat_admission.go) | 看 `chat_admission.waiting` 当前排队人数，以及 `rejected`、`timed_out`、`user_rejected`、`channel_rejected` 的增量 |
| [账务队列](../../model/synchronous_writes.go) | 分别看 `usage_writes` 中的 `wallet_token_reserves`、`wallet_token_settlements`、`channel` 和 `log`。每项平均排队时间为 `Δwait_us / Δitems`，每批平均写入时间为 `Δwrite_us / Δbatches`，单位为微秒 |
| 数据库连接池 | 对比 `usage_writes.main_pool` 和 `usage_writes.log_pool` 的 `wait_count`、`wait_us` 增量。若 `shared_pool=true`，只读主池 |
| [响应写入](../../relay/helper/stream_scanner.go) | 查看 `stream_writes` 中 `slow_writes` 和 `slow_flushes` 的增量。当前慢写阈值为 50 ms。慢写增加而账务排队平稳时，优先检查代理和客户端读取速度 |

## 短请求与高并发收尾

1.0.0 业务服务禁用 `BATCH_UPDATE_ENABLED`。在[中转负载测试](../../scripts/README.md#中转负载测试)中，对比 `qps` 与 `settled_qps` 可以区分客户端收完响应和处理器退出两个时点。对照 `burst_finish_32` 的集中结算等待和 `slow_reader_8` 的单次写入耗时，判断瓶颈来自结算还是下行回压。[逐轮数据](../../scripts/testdata/relay_p4_compare.csv)保留了历史对照，评估四服务容量需按实际网络和数据库部署重新测量。

## Rust 分词与估算实测

Linux amd64 发布构建启用 [TokenKit 原生计数](../../tokenkit/README.md#rust-分词)。下表保留更新日志引用的历史基准（`06cf9b066`，2026-12-25），用于复测对照。测量环境为 Linux amd64、两个逻辑 CPU、Go 1.26.12、Rust 1.93.1。输入为含中文注释的重复 Go 代码，按 UTF-8 字节计长，耗时取三轮中位数。数据只涵盖文本计数，不含网络或推理。

| [文本计数](../../tokenkit/tokenkit_test.go) | 两版 token 数 | 纯 Go | Rust | 加速比 |
| --- | ---: | ---: | ---: | ---: |
| GPT-4o · 1 KiB | 239 | 155.0 μs | 27.6 μs | 5.62 倍 |
| GPT-4o · 64 KiB | 16,015 | 10.445 ms | 1.758 ms | 5.94 倍 |
| GPT-4 · 64 KiB | 16,486 | 7.794 ms | 1.660 ms | 4.69 倍 |
| Claude Sonnet 4.6 · 64 KiB | 23,546 | 0.968 ms | 0.119 ms | 8.16 倍 |
| Gemini 2.5 Pro · 64 KiB | 19,180 | 0.968 ms | 0.115 ms | 8.43 倍 |

## 复测仓库已有的微基准

可在本地 Linux 上复测。为便于与两核数据比较，以下示例将进程限制在 CPU 0 和 1。文本计数基准见 [TokenKit 开发说明](../../tokenkit/README.md#开发)。

```bash
export GOWORK=off CGO_ENABLED=0 GIN_MODE=release GOMAXPROCS=2 GOMEMLIMIT=512MiB
taskset -c 0,1 go test -p=1 -mod=readonly -vet=off -run '^$' \
  -bench 'Benchmark(OaiStreamHandler|UnmarshalBodyReusableImageRequest|MultipartBodyStorage|TieredBilling_ComplexExpr|ExprRunCached)' \
  -benchtime=400ms -count=3 -benchmem \
  ./common ./relay/channel/openai ./service ./pkg/billingexpr
```

## 共享 Relay 对照

在有 `v1.1.1` 标签的 Linux amd64 完整检出中，切到要测的提交，准备仓库指定的 Go、Rust、C 编译器、GNU binutils 和四个可用逻辑核。运行 `RELAY_LOAD_CPUS=0-3 scripts/compare-shared-relay.sh`。脚本在临时目录编译 v1.1.1 和当前提交的两种 Rust 构建，按轮次更换先后顺序。当前提交需包含[负载用例](../../internal/sharedrelay/load_test.go)和[基线请求构造](../../scripts/testdata/relay-v1.1.1.go.txt)。

每组单独启动 Relay 进程和 HTTPS 模拟上游。原站经双向 TLS 依次申请方案、执行、确认，核对 10 个 token、终态及实际调用次数。每次运行预热 1 个 8 KiB 请求，随后用 32 并发发 512 个 8 KiB 请求，或用 4 并发发 20 个 9 MiB 请求。每个进程 `GOMAXPROCS=4`，Relay 的 Go 堆软限制 `GOMEMLIMIT=768MiB`。所有进程共享指定四核。测试仅覆盖内部 HTTP 执行路径，未计入 WebSocket、Midjourney、客户入口、数据库预留或账务处理。

- 字节数是执行端收到的 Execute HTTP 实体长度，不含请求行、HTTP 头和 TLS 开销。
- 首包计至站点收到第一段模型数据，总延迟计至确认回执。P99 使用最近秩法。大包每轮 20 个样本，P99 即该轮最大值。
- CPU 统计 Relay 子进程的用户态与内核态合计时间。锁等待分别记录 Go 运行时的 `/sync/mutex/wait/total:seconds` 和 Rust 准入锁累计等待时间，均可因并发超过墙钟时间。
- 常驻内存按 10 ms 间隔从 `/proc/<pid>/statm` 采样。回落比例取峰值减当前 RSS 除以峰值减预热基线。突发后在 0、0.1、0.25、0.5、1、2、4、8 秒采样，以首次达到相同比例的采样点比较。记录的是整个 Relay 进程，包含 Go 适配器与原生内存。

### 本机结果

Linux amd64，Go 1.26.12、Rust 1.97.1、jemalloc 5.4.0，逻辑核 8–11。基线为 v1.1.1，比较组在同一份基线源码上仅替换共享 Relay、内部协议及调用端，以隔离其他业务改动。两种 Rust 构建只切换分配器。执行端用 `mallctl` 读取实际版本，Rust 测试另核对脏页和延迟回收页的衰减时间均为 0。正式构建可用 `/new-api --relay-engine` 检查。复跑已提交版本时设置 `RELAY_LOAD_CPUS=8-11`，脚本的比较组将包含该提交的全部改动。

测试期间另有本机编译和 PostgreSQL 回归共享 CPU 与磁盘，第二轮期间停止了一组磁盘数据库测试。测试进程固定了核范围，未独占主机。三轮顺序分别为 Go、jemalloc、系统，jemalloc、系统、Go，以及系统、Go、jemalloc。每格按轮次列出原始测量值。共 4,788 次计时请求，18 批均为零错误。9 MiB 正文在执行端测得每次 16,777,607 B 降至 9,437,531 B，未计 TLS 开销。独立二进制样本逐字节相同，因路由头不同共 9,437,532 B。

| 负载与引擎 | 吞吐（请求/秒） | 首包 P50（ms） | 总延迟 P99（ms） | CPU（ms） | Go 等锁（ms） | Rust 等锁（ms） | 峰值 RSS（MiB） |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 32 并发 Go | 5.09 / 5.85 / 8.43 | 3835.78 / 3382.48 / 2221.36 | 10470.61 / 10102.14 / 6901.36 | 5781.25 / 4504.76 / 4121.27 | 4066924.87 / 2962885.51 / 1962359.69 | — | 74.26 / 76.06 / 76.62 |
| 32 并发 Rust 系统 | 36.57 / 25.71 / 36.52 | 273.90 / 321.74 / 240.98 | 1901.66 / 2953.09 / 2025.28 | 4415.75 / 4121.66 / 3335.13 | 1814.30 / 77.92 / 92.51 | 29.46 / 1.90 / 1.25 | 78.55 / 78.02 / 77.52 |
| 32 并发 Rust jemalloc | 31.99 / 39.20 / 28.95 | 319.44 / 246.71 / 332.11 | 2265.59 / 1893.24 / 2811.53 | 6556.21 / 4023.38 / 4362.40 | 409.41 / 2087.43 / 44.06 | 5.25 / 0.34 / 0.33 | 81.27 / 80.95 / 82.22 |
| 9 MiB Go | 1.68 / 1.88 / 2.10 | 1765.53 / 1620.42 / 1598.69 | 3403.09 / 3470.79 / 3328.65 | 6830.13 / 5994.54 / 6221.13 | 3606.63 / 2217.45 / 8682.19 | — | 562.71 / 538.53 / 552.17 |
| 9 MiB Rust 系统 | 3.47 / 3.38 / 4.05 | 755.19 / 746.44 / 711.34 | 2355.70 / 1648.78 / 1289.52 | 3343.53 / 2978.88 / 2811.77 | 37.08 / 58.78 / 0.38 | 0.02 / 0.02 / 0.02 | 278.71 / 367.83 / 304.04 |
| 9 MiB Rust jemalloc | 2.87 / 2.92 / 2.87 | 840.11 / 875.18 / 921.29 | 2272.36 / 2473.39 / 2150.00 | 3285.32 / 3334.20 / 3416.05 | 31.24 / 230.01 / 2.96 | 0.02 / 0.02 / 0.02 | 261.30 / 272.39 / 199.80 |

与 Go 基线相比，Rust 加 jemalloc 在两组负载的每轮都提高了吞吐并降低了 P99。按三轮中位数，32 并发吞吐为基线的 5.47 倍，P99 降低 77.6%，峰值 RSS 增加 5.21 MiB。大请求吞吐为基线的 1.53 倍，P99 降低 33.2%，峰值 RSS 从 552.17 降至 261.30 MiB。磁盘写入延迟影响首笔回执刷盘，生产环境需按实际磁盘重新测量。

下表为同版 Rust 在 9 MiB 突发后的常驻内存，单位 MiB，保留一位小数。静置期间没有额外请求或手动触发垃圾回收。

| 分配器与轮次 | 预热基线 | 峰值 | 0 / 0.1 / 0.25 / 0.5 / 1 / 2 / 4 / 8 秒 | 8 秒时回落比例 |
| --- | --- | --- | --- | --- |
| 系统 1 | 61.1 | 278.7 | 244.2 / 244.2 / 244.2 / 244.2 / 244.2 / 244.2 / 244.2 / 244.2 | 15.8% |
| 系统 2 | 62.4 | 367.8 | 340.5 / 340.5 / 340.5 / 340.5 / 340.5 / 340.5 / 340.5 / 340.5 | 8.9% |
| 系统 3 | 61.6 | 304.0 | 259.5 / 259.5 / 259.5 / 259.5 / 259.5 / 259.5 / 259.5 / 259.5 | 18.4% |
| jemalloc 1 | 62.6 | 261.3 | 171.4 / 171.4 / 171.4 / 171.4 / 171.4 / 171.4 / 171.4 / 171.4 | 45.2% |
| jemalloc 2 | 62.8 | 272.4 | 217.0 / 217.0 / 217.0 / 217.0 / 217.0 / 217.0 / 217.0 / 217.0 | 26.4% |
| jemalloc 3 | 63.3 | 199.8 | 170.3 / 170.3 / 170.3 / 170.3 / 170.3 / 170.3 / 170.3 / 170.3 | 21.6% |

按这组数据比较不同回落目标，jemalloc 三轮均已在最后请求结束后的首次采样达到 20%，其中两轮达到 25%。系统分配器三轮在 8 秒内均未达到 20%。这表明 jemalloc 加快了前段回收，采样无法确定具体发生在哪个请求结束时。两组均未在 8 秒内达到 50%，不能推断完全回收所需时长。大请求下，jemalloc 相对系统分配器的 CPU 时间中位数增加 11.9%，首包 P50 增加 17.2%，P99 增加 37.8%，吞吐降低 17.3%。这部分代价也包括同机负载波动，不能直接外推至其他主机。
