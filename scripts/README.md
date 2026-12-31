# 脚本

| 任务 | 入口 | 注意事项 |
| --- | --- | --- |
| 核对需求和问题登记 | [`verify_issues.py`](./verify_issues.py) | 在仓库根目录运行 `make verify-issues`，核对[待解决清单](../issue.md)和[已解决归档](../docs/issues.md)的登记、编号和验收状态。实施改动传入 `ISSUES="ISS-001 ISS-002"`，逐个核对 HEAD 中的登记。用 `make verify-issues ISSUE_BASE=origin/main ISSUE_HEAD=HEAD` 核对提交区间。检查合并提交需要支持 `--remerge-diff` 的 Git。运行 `python3 scripts/test_verify_issues.py` 在临时 Git 仓库测试 |
| 安装 1.4.0 独立服务 | [`domain-stack`](./domain-stack) | 按[四服务 Docker 安装](../docs/deployment/deployment.md#四服务-docker-安装)在仓库根目录执行 `init`，目标为仓库外的新目录，需要调整端口时分为 `prepare` 和一次性 `bootstrap`。重启在安装目录使用 `docker compose up -d` |
| 检查版本并推送发布标签 | [`publish`](./publish) | 先执行 `scripts/publish --check <tag>`，再按[发布流程](../docs/deployment/deployment.md#维护者发布)操作 |
| 截取个人日志及管理员列表、时间线和传输面板 | [`usage-log-screenshots.mjs`](./usage-log-screenshots.mjs) | 准备 `web/dist`、Chrome、中文字体和 `playwright-core` 后，从仓库根执行 `node scripts/usage-log-screenshots.mjs`。仅使用合成数据，桌面和移动端截图输出到 `screenshots/` |
| 测量真实上游响应时间 | [`time_test.sh`](./time_test.sh) | `./scripts/time_test.sh <domain> <key> <count> [<model>]` 会真实调用上游并计费 |
| 在临时 PostgreSQL 上运行测试 | [`with-test-postgres.sh`](./with-test-postgres.sh) | 仅供 GitHub 托管 Linux 运行器调用，自动清理隔离的容器与网络。Ubuntu 24.04 单测分片用 `--native <命令>` 在内存盘初始化独立 PostgreSQL 16 实例，仅监听回环地址，退出时清理 |
| 复现 CI 根模块测试分片 | [`test-go-shard.py`](./test-go-shard.py) | 按[本地验证](../docs/deployment/local-development.md#go)准备嵌入页和隔离的 PostgreSQL，从仓库根目录运行 `python3 scripts/test-go-shard.py matrix` 列出包和分片序号。用 `python3 scripts/test-go-shard.py controller 1` 复现一片。用 `other` 选择剩余包。完整静态检查单独运行 `GOWORK=off go vet ./...` |
| 验证中转性能与逐笔对账 | [`relay_load.sh`](./relay_load.sh) | 本地使用模拟上游和临时数据库 |
| 对比共享 Relay 吞吐与内存回收 | [`compare-shared-relay.sh`](./compare-shared-relay.sh) | Linux 本机，按[对照步骤](../docs/architecture/relay-performance.md#共享-relay-对照)复跑 |

`time_test.sh` 依赖 `curl`、`awk` 和 `bc`。测试本站时，`<domain>` 填域名和站点前缀，例如 `user.example.com/retail`。省略协议和尾斜杠。脚本会追加 `/v1/chat/completions` 并通过 HTTPS 请求，默认模型为 `gpt-3.5-turbo`。输出包含各次请求的状态码和耗时，以及平均值和标准差。

## 中转负载测试

在本地 Linux 的仓库根目录执行。需要非 root 用户、Go、支持 `jit=off` 的 PostgreSQL 服务端和配套客户端工具（如 PostgreSQL 16）、`redis-server`、`redis-cli` 和 `taskset`。

```bash
./scripts/relay_load.sh
```

以下 Redis 模式和可选钱包回执仅供隔离测试对比。1.0.0 业务进程禁用 Redis 并强制写入[钱包回执](../docs/deployment/environment-variables.md#钱包写入回执)。

脚本用临时目录和 Unix 套接字启动独立的 PostgreSQL 和 Redis，网关与模拟上游只监听回环地址。脚本及子进程共用最多两个逻辑 CPU，退出时清理临时实例和数据。

[TestRelayLoad](../router/relay_load_test.go) 分别在数据库直读和 Redis 热缓存下运行 23 个场景。标准输出应有 46 行 JSON，跳过测试导致记录不全时脚本会报错。Linux 还会运行双进程共享钱包测试，另核对 64 笔请求的余额、渠道用量、交易回执和消费明细，这些请求不计入性能结果。

### 选择场景与配置

| 关注点 | 场景或设置 |
| --- | --- |
| 账户争用 | 对比 `hot_32` 和 `users_32`，分别观察同账户和分散账户的短请求 |
| 流式写入 | `burst_finish_32` 让 32 条流集中结束。`slow_reader_8` 增大帧并缩小 TCP 缓冲区，模拟客户端回压 |
| 混合流量 | `mixed_20` 和 `mixed_40` 分别发出 200 和 400 笔请求。10% 的客户端共用一个账户，每个客户端发送 7 笔 SSE 和 3 笔短请求 |
| 结算核对 | `trusted_8` 验证跳过预扣后的入账，`subscription_8` 核对订阅消耗和钱包余额 |
| 长流 | `TEST_RELAY_LONG_STREAM=1` 在两种缓存模式下各加一组 8 路、持续一分钟的 SSE，共输出 48 行 |
| 连接池 | `TEST_RELAY_POOLS` 默认为 `8/8`。主库上限可设为 1–32，日志库为 1–8 或 0。`8/0` 表示共用 8 个连接，等待只记入 `main_wait_us` |
| 消费日志与回执 | 用 `CONSUME_LOG_LANES` 和 `CONSUME_LOG_WAIT_US` 调整合批。设置 `WALLET_WRITE_RECEIPTS=true` 验证[钱包回执](../docs/deployment/environment-variables.md#钱包写入回执) |

### 读取结果

| 字段 | 含义 |
| --- | --- |
| `qps`、`settled_qps` | 分别以客户端请求全部结束、最后一个网关处理器退出为终点计算每秒请求数 |
| `short_us`、`stream_us` | 短请求和流式请求的客户端耗时 |
| `stream_tail_us`、`post_flush_us` | 分别从上游发出末组帧、网关末次刷新返回起，计至处理器退出 |
| `max_write_us` | 每条流最慢一次写入或刷新的耗时，包含调度等待 |
| `hold`、`user`、`channel`、`log` | 钱包预扣、补扣、渠道统计和消费日志。每组依次记录项目数、批次数、累计排队微秒数、累计写入微秒数 |
| `redis.calls`、`redis.commands` | 客户端调用次数与命令数。流水线计一次调用，内部命令分别计数 |
| `main_wait_us`、`log_wait_us` | 主库、日志库连接池的累计等待时间，单位为微秒 |

上表的请求耗时数组依次为 P50、P95、P99，单位为微秒。没有样本的分组返回 `null`。历史逐轮数据保存在 [testdata](./testdata/)，比较前请核对并发数、缓存模式和计时终点。解读方法见[短请求与高并发收尾](../docs/architecture/relay-performance.md#短请求与高并发收尾)。

## 其他工具

- [demo-browser.mjs](./demo-browser.mjs) 由 [TestDemoBrowser](../internal/siteapp/process_test.go) 启动，通过标准输入接收临时测试账号，验证内嵌企业 Demo、独立标签页中的完整个人站及会话隔离。命令见[企业站验证](../docs/deployment/local-development.md#企业站验证)。

- [`electron/build.sh`](../electron/build.sh) 可在本地 `electron/` 目录执行。[现有 Windows 工作流](../.github/workflows/electron-build.yml)直接运行 `npm run build:win` 打包。
- [`web/scripts/`](../web/scripts/) 提供前端翻译同步、版权头和格式化工具，由 `web/package.json` 的脚本调用。
