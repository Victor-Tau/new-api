# 中转性能分析与 Rust 分词实测

在两核、模拟上游的测试中，**64 KiB 的 GPT-4o 请求改用 Rust 分词后，网关处理耗时从 11.77 ms 降到 3.38 ms，减少 71.3%**。1 KiB 非流式请求的降幅为 9.3%。这些数据只反映网关开销，不含模型推理和外部网络等待。

| 观察到的现象 | 优先检查 |
| --- | --- |
| 长输入发往上游前等待较久 | [分词与估算](#rust-分词与估算实测)，确认构建是否启用 Rust |
| 短输入、长输出时 CPU 偏高 | [SSE 事件写入](#流式输出与事件写入)，按帧数对比编码和刷新成本 |
| 流结束后仍需等待 | [账务队列、连接池和客户端回压](#如何定位线上等待) |
| 图片和文件请求占用较多内存 | [请求体解析与复制](#大请求与计费表达式) |

## 测量范围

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

默认开启 `CountToken`。[请求预扣](../../relay/request_billing.go#L23)在渠道重试循环之前调用[请求计数](../../service/token_counter.go#L59)。GPT 和 o 系列使用 tiktoken，Claude 和 Gemini 使用[字符类别加权估算](../../tokenkit/tokenkit.go#L149)。两条路径的精度目标不同，直接切换到估算会改变预扣依据。

单独测量预热后的 GPT-4o 分词时，输入从 16 KiB 增至 256 KiB，耗时从 2.53 ms 增至 39.28 ms，累计分配从 1.10 MB 增至 17.61 MB。

在 64 KiB GPT-4o Chat 请求中，[TokenKit](../../tokenkit/tokenizer.go#L27) 占进程 CPU 采样的 67.04%，占累计 Go 堆分配的 84.21%。其中 `regexp2.FindNextMatch` 占进程 CPU 的 45.15%，BPE 合并函数 `mergePairs` 占 6.55%。创建正则匹配对象的 `newMatch` 占累计分配的 63.02%。因此 Rust 实现同时处理预分词、词表查询和 BPE 合并。

## 流式输出与事件写入

在 1 KiB 输入、1,024 个内容帧的 Responses 场景中，分词仅占 CPU 的 2.71%，[writeStreamEvent](../../relay/helper/common.go#L240) 占 CPU 的 37.70%、累计分配的 49.46%。当前路径分别格式化并渲染 `event` 和 `data` 字段，再刷新响应。[Chat 路径](../../common/custom-event.go#L97)已经采用单次写入发送数据和分隔符。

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
