# Agent Note: 原站预留和入账，共享服务只执行一次

Status: implemented

## Problem

企业的[三层额度](./2026-12-29-organization-ledger.md)由同一笔交易保护。个人站还要在钱包和订阅中选择付款来源。共享转发进程如果直接持有两站数据或自行换渠道，重试可能越过[站点归属](./2026-12-29-site-boundaries.md)、合同报价与预留。进程在发出请求和写回用量之间退出时，仅凭网络错误无法判断是否产生费用。

## Decision

[分域运行](./2026-12-30-domain-services.md)时，[原站](../../../../controller/shared_relay.go)先把授权范围收窄到一个候选。Plan 只接受站点、渠道、对外模型、版本、请求和尝试编号、流式标记及内容摘要。平台进程无权申请或执行方案。原站算价、预留并保存结算引用后，才用 Execute 发送按协议筛选的调用内容。[执行端](../../../../internal/sharedrelay/server.go)通过双向 TLS 核对服务，再核对绑定请求体和路径的短时授权、方案、版本、期限与本机限定的上游目的地。认证依据见 [ASVS 5.0.0](https://asvs.owasp.org/) 和 [OWASP 微服务指南](https://cheatsheetseries.owasp.org/cheatsheets/Microservices_Security_Cheat_Sheet.html)。

请求发出前按业务域、尝试编号独占创建[回执记录](../../../../internal/sharedrelay/journal.go)，落盘后才连接上游。同号同内容只回送终态，变更结算号、站点或请求体都会失败。记录不含原始请求、模型回复或密钥。[紧急禁用名单](../../../../internal/sharedrelay/upstream.go)由执行端本地维护。申请方案和执行前都要重新读取，旧方案和配置回退不能解除本地禁用。原站持久化终态后确认，确认过的文件至少保留一天，未确认文件等待原站补取。浏览器中断后，执行端继续在原截止时间内读取回执。

原站在入账前冻结金额。个人站在同一事务内调整钱包或订阅、Key、用量和[处理状态](../../../../model/shared_relay.go)。企业站沿用预留的结算号、账期、成员和价格摘要。已提交但未更新处理状态时，原站用相同操作号复核原流水。只有确认未送出或执行端明确拒绝的尝试才释放。若结果尚不明确，则保留预留。

[内部 HTTP 协议](../../../../internal/sharedrelay/wire.go)把执行授权与经过筛选的请求参数分别编码成带四字节大端长度的 JSON 头，原始正文紧随其后。每个头连同长度最多 1 MiB。计划摘要覆盖请求参数头及正文。双向 TLS 上的一次性授权绑定执行路径与全部传输字节。原站分段计算摘要并直接发送，执行端按实际长度接收并验证后解析。响应中，长度最高位区分 JSON 控制帧和原始数据帧，插件审计、响应头和最终回执各传一次。WebSocket、任务与配置发布沿用独立协议。

正式版把 [Rust 执行引擎](../../../../internal/sharedrelay/engine/src/admission.rs)与 Go 适配器静态链接在同一进程。两站独立维护方案与并发计数，单站点最多同时执行 32 个，单域最多 128 个。[执行流程](../../../../internal/sharedrelay/engine/src/execution.rs)读取同号回执、核对引用和指纹、独占写入待确认记录后，才按[请求协议和路径](../../../../internal/sharedrelay/engine/src/route.rs)派给原有适配器。返回时再次核对待确认记录，保存终态并生成帧头。适配器运行期间原生函数已返回，等待 SSE 时不会占用跨语言调用的系统线程。原站的流式回调只在本帧处理期间借用字节。申请名额后先释放域锁，再独占[持久化回执](../../../../internal/sharedrelay/engine/src/journal.rs)。落盘时仍占名额，失败要归还。只有同一域、同一尝试号的请求等候这次刷盘。文件名和 JSON 字段跨版本兼容，原站可凭旧引用补取并确认，不能凭旧执行消息重发。原生缓冲区由 jemalloc 管理，脏页和延迟回收页的衰减设为零。Go 适配器的堆和 TokenKit 的独立运行时分别管理，测量回落要看整个 Relay 进程。

[WebSocket](../../../../internal/sharedrelay/websocket.go) 和[异步任务](../../../../internal/sharedrelay/task.go)与普通 HTTP、Midjourney 共用一个执行引擎。握手建连和每次发送前核对发布版本和有效期。建连后先归还名额，等原站提交首帧时重新申请。Responses 和 Realtime 显式发起的 `response.create` 在终态或断开时释放名额。Realtime 其他独立帧只在发送期间占用名额。等待原站、空闲检查和等待下一轮都不占用名额。类型 65 的专用确认与压缩仍由 CPR Transfer 处理。

任务方案按域和尝试号一次性消费，Go 只在内存中保留适配器和请求。引擎按方案绑定的渠道、模型、正文摘要及当前发布版本核验，提交期限保留十分钟。先写待确认回执再调适配器。成功回执可以补入上游任务号，不能修改账号、渠道、插件和站点。任务轮询与产物读取使用当前有效配置并占用同一组执行名额，仍要逐个核对原任务绑定。重启后只能补取证据，不能据此重新派发。

## Alternatives considered

- JSON 中保留二进制成员能简化编解码，但两次 Base64 让 9 MiB 正文接近 16 MiB，流式响应也会多一次编码和解码。
- 将整个执行器拆成额外的网络服务可以单独部署 Rust 组件，但会再次跨进程搬运正文，还要复制渠道、任务和插件的运行时状态。同进程保留现有双向 TLS、上游适配器和类型 65 独立传输规则。
- 直接重发调用能缩短部分瞬时错误的恢复时间。上游可能已经执行，或已向客户返回首段，重复调用会产生新的费用。
- 保存原始请求可以重算依赖请求参数的表达式。请求中可能含提示词和身份信息，故只保存数值快照、结算结果和必要的关联字段。

## Consequences

[执行端](../../../../internal/sharedrelay/native.go)按渠道类型调用既有适配器。普通请求、SSE、Responses 和 Realtime 受发布版本和本机凭据限制。[任务插件](../../../../internal/sharedrelay/task.go)在执行端生成短期方案，返回计价所需的事实。原站预留并写入[派发记录](../../../../model/task_dispatch.go)后才提交。持久绑定包含原站、渠道、执行账号引用及上游任务号。查询和产物读取仍要经过原站鉴权。失去明确回执时保留待核对记录，禁止盲目退款或重复提交。

共享端采用单实例本地目录。运维须保留未确认回执并监控空间。原站按 `shared_relay_attempts` 中的域、站点、请求、尝试和结算编号核对。恢复时有完整金额则重用，只有回执时使用[受限的原价快照](../../../../service/shared_relay.go)。缺少请求相关计价条件、订阅跨过重置边界、用量缺失等情况保留 `review`，由原站核查。个人消费日志与业务账本分开。原站只为已入账且启用消费日志的请求补投，日志库按尝试号串行去重。个人站在本地价格快照中保留请求来源 IP 和额度单位。补投时使用原实扣金额和原 IP，普通文本回执满足重算条件且与原实扣一致时才补入[基准金额和各步折扣](../feature/2026-12-31-retail-pricing.md)。旧快照未保存的来源保持为空。补投无法重建完整诊断或消费图表。

四个服务须同步切换程序。执行帧与早期 JSON 执行协议不兼容。普通开发构建保留 Go 实现，双实现必须用同一组用例验证。GNU 链接器把 Relay 静态库除 C 接口以外的符号本地化，避免与 TokenKit 的 Rust 运行时、分配器及异常处理符号冲突。

## Verification

[执行测试](../../../../internal/sharedrelay/server_test.go)覆盖并发重复、跨域拒绝、撤权、过期、回执确认和首段后断流。[原站回执测试](../../../../model/shared_relay_test.go)检查相同事件并发落库和内容冲突。准备独立 PostgreSQL 测试库后执行 `TEST_DOMAIN_DATABASES=1 go test ./router -run TestSharedRelaySiteCutover -count=1`，[两站联调](../../../../router/shared_relay_test.go)使用实际路由、双向 TLS 和模拟 HTTPS 上游，核对发出前预留、资金变化、重启后重放和待核对记录。本地 PostgreSQL 9.6.24 和 18.7 均通过。测试在两站分别阻断回执持久化和结算终态更新，重新初始化数据库连接并调价后重复补收。个人站还检查消费日志查重、订阅释放重放和跨周期拒绝。

运行 `make build-shared-relay` 后，分别执行 `go test -count=1 ./internal/mesh ./internal/sharedrelay` 和带 `-tags relay_rust` 的相同用例。回归包含 9 MiB 传输、首笔回执落盘受阻和失败、并发限额、升级前未确认回执的补取与确认。[压测](../../../../docs/architecture/relay-performance.md#共享-relay-对照)分别记录接收字节数、吞吐量、延迟、锁等待及常驻内存。

准备 `newapi_test` 和 `organization_users_test` 两个隔离库并设置 `TEST_POSTGRES_DSN` 指向前者。分别用默认开发构建和 `-tags relay_rust` 运行 `TEST_DOMAIN_DATABASES=1 go test -count=1 -run '^TestShared(RelaySite|Socket|Task)Cutover$' ./router`。[连接用例](../../../../router/shared_websocket_test.go)检查两站的多轮 Responses、Realtime 与私有 CPR。[任务用例](../../../../router/shared_task_test.go)在两站检查提交前预留、跨域隔离、轮询、重复提交拒绝和回执补取。执行层另检查站点名额用满时的任务读取、连接空闲与断开后的名额归还、任务发布版本变化及跨协议误用。

[运行单元与配置协议](./2026-12-30-domain-services.md)约束哪些服务可以申请方案，以及版本不一致时何时停止执行。
