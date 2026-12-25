# 中转性能瓶颈与 Rust 重构建议

初始分析基于 new-api `v0.2.3`（`41efeb960`），测量日期为 2026-12-25。后续实现的 [Rust 分词与估算](#rust-分词与估算实测)单独做了对照测试。

**长上下文请求的首要瓶颈是 [TokenKit](../../tokenkit/tokenizer.go#L27) 的 GPT 分词路径。** 在 64 KiB 混合代码输入、64 个内容帧的 Chat 请求中，分词占进程 CPU 采样的 67.04%，占累计堆分配的 84.21%。换成 1 KiB 输入、1,024 个内容帧的 Responses 请求，分词只占 CPU 的 2.71%。重构顺序应随实际流量调整。

| 主要负载 | 实测热点 | 优先行动 |
| --- | --- | --- |
| GPT 长上下文、代码和工具历史 | 正则切分及匹配对象分配 | 使用 Rust 分词并观察发往上游前的耗时 |
| 短输入、长流式输出 | SSE 事件编码、写入和逐帧解析 | 先在 Go 中合并同一事件的写入，保留逐事件刷新 |
| 高并发短请求、流集中结束 | 钱包预扣、结算、渠道统计和日志写入排队 | 分开测量排队、写库、连接池等待和客户端回压 |
| 图片和文件上传 | 表单解析、缓冲和复制 | 按实际文件大小与缓存方式复测，再决定是否迁移 |

## 本地中转基准

测试使用 Linux amd64、AMD EPYC 7B13、Go 1.26.12，进程绑定逻辑 CPU 0、1，`GOMAXPROCS=2`，`GOMEMLIMIT=512MiB`，`CGO_ENABLED=0`。各场景串行执行，表中耗时和分配量取三轮中位数。CPU 与内存使用 pprof 另行采样，调用栈累计占比包含子调用，不能相加。MB、KB 按十进制计，分配量表示每次操作累计分配的 Go 堆字节数，不代表常驻内存。

单客户端通过 Gin 调用[渠道分发](../../middleware/distributor.go)和[中转入口](../../controller/relay.go)，使用合成用户上下文、内存渠道缓存和单连接内存 SQLite，执行钱包预扣、分层计费、结算和消费日志写入。模拟上游连续返回内容帧和完整用量，内存写入器接收响应。测试核对了返回内容、用量、金额和消费日志条数。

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

本轮未覆盖鉴权、Redis、真实网络和模型等待、任务插件或发布版 PGO。表中数据用于定位网关本地开销，不能直接推算生产 QPS 或用户感知的首字延迟。

## 长输入的主要成本在正则切分

默认开启 `CountToken`。[请求预扣](../../relay/request_billing.go#L23)在渠道重试循环之前调用[请求计数](../../service/token_counter.go#L59)。GPT 和 o 系列使用 tiktoken，Claude 和 Gemini 使用[字符类别加权估算](../../tokenkit/tokenkit.go#L149)。两条路径的精度目标不同，直接切换到估算会改变预扣依据。

以下单独测量预热后的 `tokenkit.Count`，输入是含中文注释的重复 Go 代码，长度按 UTF-8 字节计算。

| 模型 | 输入 | 计数耗时 | 累计分配 | 分配次数 |
| --- | ---: | ---: | ---: | ---: |
| GPT-4o | 1 KiB | 0.15 ms | 66 KB | 1,282 |
| GPT-4o | 16 KiB | 2.53 ms | 1.10 MB | 21,303 |
| GPT-4o | 64 KiB | 10.08 ms | 4.40 MB | 85,730 |
| GPT-4o | 256 KiB | 39.28 ms | 17.61 MB | 343,083 |
| Claude Sonnet 4.6 | 64 KiB | 0.91 ms | 0 B | 0 |
| Gemini 2.5 Pro | 64 KiB | 0.88 ms | 0 B | 0 |

回到 64 KiB GPT Chat 中转场景，`regexp2.FindNextMatch` 占整个进程 CPU 采样的 **45.15%**，BPE 合并函数 `mergePairs` 占 **6.55%**。单是创建正则匹配对象的 `newMatch` 就占累计分配的 **63.02%**。只移植 BPE 合并循环会遗漏最大的开销。

## 长输出先优化 SSE 事件写入

1,024 个内容帧的 Responses 场景中，[writeStreamEvent](../../relay/helper/common.go#L240) 占 CPU 的 37.70%、累计分配的 49.46%。当前路径分别格式化并渲染 `event` 和 `data` 字段，再刷新响应。[Chat 路径](../../common/custom-event.go#L97)已经采用单次写入发送数据和分隔符。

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

下表来自仓库的 [P4 历史原始数据](../../scripts/testdata/relay_p4_compare.csv)，筛选 `build=p4` 后按场景取五轮中位数。该组使用两核、临时 PostgreSQL、Redis 热缓存和模拟上游，与本次 SQLite 单请求基准分开解读。结算吞吐以处理器退出为终点，客户端 P99 以读完响应为终点。

| 历史场景 | 结算吞吐（笔/秒） | 短请求 P99 | SSE 请求 P99 |
| --- | ---: | ---: | ---: |
| 同账户 32 并发 | 1,005.98 | 45.01 ms | — |
| 分散账户 32 并发 | 764.44 | 65.63 ms | — |
| 有效订阅 8 并发 | 285.61 | 48.52 ms | — |
| 混合 40 并发 | 603.30 | 53.02 ms | 104.28 ms |

混合组每轮 400 笔，钱包预扣和补扣累计排队分别为 708 ms、707 ms，渠道统计和日志累计排队分别为 337 ms、236 ms，主库连接池累计等待中位数为零。32 路流集中结束时，末次刷新至处理器退出的 P99 为 9.51 ms。慢读组同一指标仅 5.26 ms，单流最慢写入或刷新的 P99 却达到 848.70 ms。两类负载需要分别处理账务排队和客户端回压。

线上可对[管理员性能接口](../../controller/performance.go) `GET /api/performance/stats` 做两次采样。对 `data.usage_writes` 中的预扣、结算、渠道和日志队列，分别计算 `Δwait_us / Δitems` 与 `Δwrite_us / Δbatches`，分母为零时跳过。再对照主库和日志库连接池等待，以及 `data.stream_writes` 的慢写和慢刷新增量。

## 大请求与计费表达式

[请求体微基准](../../common/body_storage_test.go#L197)中，1 MiB 图片 JSON 从已有内存请求体解码，普通模式耗时 214 μs、分配 1.06 MB，无复制模式耗时 24 μs、分配约 2.8 KB。8 MiB multipart 文件流解析耗时 20.79 ms、分配 4.24 MB，表单内存阈值为 1 MiB，临时目录使用 tmpfs。该结果不含网络下载和媒体转换。图片业务应先核对文件大小分布、重复读取与重新编码次数。

[缓存后的计费表达式](../../pkg/billingexpr/billingexpr_test.go#L1147)执行耗时 5.58 μs。现有数据支持保留 Go 实现，把优化重点放在分词、事件写入及账务排队。

## Rust 分词与估算实测

本次对照使用同一工作树的纯 Go 和 Rust 两种构建。Rust 版本由 Rust 1.93.1 编译为静态库，通过 cgo 接入，使用 `tokenkit_rust,netgo,osusergo` 标签。运行环境和输入同上，未使用发布版的 PGO 配置。两个版本按 Go、Rust、Rust、Go、Go、Rust 的顺序串行执行，每轮基准目标时长 450 ms，取三轮中位数。下表以本次配对测量为准。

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

## 复测仓库已有的微基准

以下命令仅用于 GitHub Actions 的 Linux 运行器。将步骤推送到测试分支，在运行器的仓库根目录执行。示例将编译和测试进程都限定在两个逻辑核上。下列命令仅覆盖仓库已有基准。文本计数基准的复测命令见 [TokenKit 开发说明](../../tokenkit/README.md#开发)。中转分段计时和 SSE 对照使用独立临时测试程序，未随项目提交。

```bash
export GOWORK=off CGO_ENABLED=0 GIN_MODE=release GOMAXPROCS=2 GOMEMLIMIT=512MiB
taskset -c 0,1 go test -p=1 -mod=readonly -vet=off -run '^$' \
  -bench 'Benchmark(OaiStreamHandler|UnmarshalBodyReusableImageRequest|MultipartBodyStorage|TieredBilling_ComplexExpr|ExprRunCached)' \
  -benchtime=400ms -count=3 -benchmem \
  ./common ./relay/channel/openai ./service ./pkg/billingexpr
```
