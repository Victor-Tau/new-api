# 脚本

| 脚本 | 用途 | 用法 |
| --- | --- | --- |
| [`publish`](./publish) | 检查版本、归档更新日志并推送发布标签，详见[部署指南](../docs/deployment/deployment.md#维护者发布) | `scripts/publish --check v0.2.0` |
| [`time_test.sh`](./time_test.sh) | 连续请求 `/v1/chat/completions`，输出每次的状态码和耗时，以及平均值和标准差 | `./scripts/time_test.sh <domain> <key> <count> [<model>]` |
| [`relay_load.sh`](./relay_load.sh) | 在临时 PostgreSQL 和 Redis 上用模拟上游验证短对话、SSE 和逐笔对账，标准输出为 JSON Lines | `./scripts/relay_load.sh > /tmp/relay-results.jsonl` |

`time_test.sh` 依赖 `curl`、`awk` 和 `bc`，固定使用 HTTPS，`<domain>` 不带协议前缀。模型默认为 `gpt-3.5-turbo`。每次请求都会真实调用上游并计费。

`relay_load.sh` 会编译测试程序，仅在推送后的 GitHub Actions 工作流中运行。下文涉及编译的命令均用于远程运行器。脚本需要普通用户、Go、PostgreSQL 服务器与客户端工具、`redis-server` 和 `redis-cli`。WAL 采样使用 PostgreSQL 10 起提供的函数。在 Linux 上还需要 `taskset`。脚本将 CPU 亲和性收窄至已有范围的前两个逻辑 CPU，数据库和缓存子进程继承该范围。可用 `taskset` 在调用脚本前指定核心。应选用有足够内存和磁盘空间的 GitHub 托管运行器。

脚本在临时目录下创建私有 PostgreSQL 和 Redis 实例，只使用 Unix 套接字。网关与模拟上游只监听回环随机端口。退出时停止自建实例并清理数据。不会使用配置中的主库、日志库和真实模型。默认输出 46 行，如果发生跳过而未收齐结果，脚本会退出并报告错误。执行 `TEST_RELAY_LONG_STREAM=1 ./scripts/relay_load.sh > /tmp/relay-long.jsonl` 可加测两组各一分钟的 8 路 SSE。

P2 新增 32 路集中结束、32 路同账户和分散账户短请求。支持时采样 `pg_stat_user_tables` 的更新数、HOT 更新数和死元组估计变化。见 [P2 逐轮数据](./testdata/relay_p2_20261222.csv)和[单行基准](./testdata/relay_p2_micro_20261222.csv)。

P1 的时长字段以 `_us` 标记微秒，吞吐量按每秒请求数统计。[端到端数据](./testdata/relay_load_20261222.csv)、[微基准数据](./testdata/relay_micro_20261222.csv)和[每帧 CPU 数据](./testdata/relay_cpu_20261222.csv)各自按轮保存。

P3 增加混合流量、信任额度旁路和有效订阅。每个缓存模式下的 `mixed_20` 用 20 个并发客户端发出 200 笔请求，两个客户端共用热点账户，另外 18 个各用一个账户。每个客户端分别发送 7 笔 SSE 和 3 笔短请求。`trusted_8` 检查未预扣时的实际入账，`subscription_8` 逐笔核对费用并验证订阅总消耗和钱包余额。`redis.calls` 统计客户端逻辑调用，流水线计一次，`commands` 统计命令数，`eval` 与 `evalsha` 单独统计非流水线脚本调用。均不包含客户端内部重试。

`TEST_RELAY_POOLS=12/4 ./scripts/relay_load.sh` 按主库和日志库分别限制连接数。测试范围为主库 1 至 32、日志库 1 至 8，默认 `8/8`。`8/0` 表示两者共享一个上限为 8 的池，共享等待只计入 `main_wait_us`。每轮核对实际池上限。测试专用 PG 的连接上限为 50，包含采样连接。

日志合批对照可设置 `CONSUME_LOG_LANES` 和 `CONSUME_LOG_WAIT_US`，输出的 `log_lanes`、`log_wait_target_us` 为本轮配置。记录中的 `log` 依次给出消费明细数、批次数、项目累计排队微秒和批次累计写入微秒。入队后仍须等待落库完成。

使用 `WALLET_WRITE_RECEIPTS=true ./scripts/relay_load.sh` 在临时主库验证交易回执。脚本核对普通钱包的预扣与补扣回执之和、令牌和请求归属，信任旁路只验证补扣，取消与订阅另按原有余额及明细核对。

在 Linux 上，脚本还会独立运行 [TestRelaySharedWallet](../router/relay_load_test.go)。两个网关子进程分别使用 4 个数据库连接、4 路并发，向同一个账户和令牌各发送 32 笔请求。它们共享私有 PostgreSQL 中的新 schema 和临时 Redis 的 1 号库。用例固定开启回执，逐笔验证预扣、补扣和消费明细，再核对余额、渠道用量和看板。`TEST_RELAY_PARENT_PID` 仅在用例内部传递。对账失败时脚本退出，这 64 笔不计入 46 或 48 行性能结果。

P4 的[新旧版本对照数据](./testdata/relay_p4_compare.csv)及[各场景中位数](../docs/architecture/relay-performance.md#短请求与高并发收尾)可用于分析排队与回压。本阶段追加 `mixed_40`，其中 4 个客户端共用热点账户。两组混合流量的短请求与流式请求各占 30% 和 70%。`short_us`、`stream_us` 分别统计两类请求的客户端时长，`stream_tail_us` 只统计上游开始发末组帧至网关退出的流式请求时长，`post_flush_us` 从网关末次 Flush 返回开始计时。`max_write_us` 取每条流最慢一次 Write 或 Flush 的耗时，含调度等待，不能代表客户端收齐数据。以上数组为 P50、P95、P99 微秒。`hold` 为钱包预扣批次，字段顺序同 `log`。`slow_reader` 为每个内容帧增加 48 KiB 非计费字段，缩小回环 TCP 缓冲区，模拟实际写入回压，与历史小帧数据分开看。

以下脚本与所在模块绑定，保留在原位：

| 脚本 | 用途 |
| --- | --- |
| [`electron/build.sh`](../electron/build.sh) | 仅供 GitHub Actions 在 `electron/` 目录构建前端、Go 二进制和桌面安装包 |
| [`web/scripts/`](../web/scripts/) | 前端 i18n 同步、版权头和格式化工具，由 `web/package.json` 的 scripts 调用 |

编译和测试流程见[开发与远程编译](../docs/deployment/local-development.md)。
