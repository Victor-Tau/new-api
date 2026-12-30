# 环境变量

本页列出服务端部署配置。程序启动时会读取工作目录下的 `.env`，已存在的系统环境变量优先。[任务产物配置](#任务产物)在读取该文件前初始化。配置样例见 [`deploy/.env.example`](../../deploy/.env.example)。

```bash
cp deploy/.env.example .env
```

仓库的 Compose 样例使用 `env_file: .env`，显式的 `environment` 优先。另需设置 `POSTGRES_PASSWORD` 和 `REDIS_PASSWORD`，用于初始化数据库和缓存，建议各用 `openssl rand -hex 24` 生成。发布流水线的 `RELEASE_SIGNING_KEY` 仅用于构建签名，绝不能放入运行配置。

布尔值使用 `true` 或 `false`。标注“仅 `true`”的变量只认小写的 `true`。

## 必须关注

所有环境都需要 `SQL_DSN`。仓库的 Compose 样例根据 `POSTGRES_PASSWORD` 自动设置此变量。生产环境还应设置 `SESSION_SECRET` 和 `TRUSTED_PROXIES`。使用 HTTPS 控制台时还需设置 `SESSION_COOKIE_SECURE` 和 `SESSION_COOKIE_TRUSTED_URL`。

首次部署与升级都从 `/platform/` 开始。健康检查固定使用 `GET /platform/api/status`。默认个人站入口为 `/retail/`，个人 OpenAI Base URL 为 `https://example.com/retail/v1`。公开服务地址设置为域名根地址，例如 `https://example.com`。更换站点前缀涉及客户端、OAuth 与支付回调，详见[切换步骤](./deployment.md#从旧版迁移)。

## 服务

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CPR_TRANSFER_PROFILES_FILE` | 空 | [独立 CPR 渠道](../guides/channel-settings.md#独立-cpr-渠道)的只读 JSON 配置清单。专属传输仅用于类型 65，不改变其他渠道的请求限制。[远程 Rust 网关管理](./deployment.md#远程-rust-网关)也会核对这份清单，另需只读 SSH 清单。远端的 `RUNTIME_DIRECTORY` 由 systemd 用户服务设置，无需在应用环境中配置 |
| `HOST` | 空 | 监听地址，空表示所有网卡 |
| `PORT` | `3000` | 监听端口，优先于 `--port` |
| `RETAIL_SITE_PATH` | `retail` | 首次迁移登记的个人站路径段，不带斜杠。后续启动须与登记值一致，否则启动失败。`retail` 和 `platform` 始终保留，企业不能占用 |
| `SHUTDOWN_TIMEOUT_SECONDS` | `120` | 收到停止信号后等待 HTTP 请求结束的秒数。容器停止宽限期还需为后台任务、退款、记账和看板统计额外预留至少 55 秒，其中看板写入最多等待 5 秒 |
| `DEFAULT_LANGUAGE` | `en` | 日志语言，以及对方未指定语言时的消息和邮件语言：`en` 或 `zh-CN` |
| `GIN_MODE` | release | 设为 `debug` 时启用 Gin 调试模式 |
| `DEBUG` | `false` | 调试日志，仅 `true` |
| `ERROR_LOG_ENABLED` | `false` | 记录并展示错误日志 |

## 会话与安全

详见[用户鉴权与登录会话](../architecture/authentication.md)。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SESSION_SECRET` | 每次启动随机生成 | 鉴权密钥，重建容器时保持不变。设为 `random_string` 时拒绝启动 |
| `CRYPTO_SECRET` | 同 `SESSION_SECRET` | 缓存键摘要等用途的密钥；未设置任何密钥时每次启动随机生成 |
| `SESSION_COOKIE_SECURE` | `false` | 启用 Secure Refresh Cookie 和来源校验，用于 HTTPS 控制台 |
| `SESSION_COOKIE_TRUSTED_URL` | 空 | Secure 模式下必填的 HTTPS Origin，逗号分隔。仅填写协议、主机和可选端口，不含站点路径。非 Secure 模式不得设置 |
| `TRUSTED_PROXIES` | 回环与私网地址 | 可信反向代理的 IP/CIDR，或 `none` |
| `TRUSTED_REDIRECT_DOMAINS` | 空 | 支付回跳地址允许的域名，包含子域名，逗号分隔 |
| `PASSWORD_LOGIN_ENCRYPTION_ENABLED` | `false` | 加密登录请求中的密码，不能替代 HTTPS |
| `ACCOUNT_PASSWORD_HASH_ALGORITHM` | `argon2id` | 新密码的哈希算法：`argon2id` 或 `bcrypt` |
| `USER_SESSION_ACTIVE_LIMIT` | `50` | 每用户活跃会话上限 |
| `USER_SESSION_ISSUANCE_LIMIT` | `100` | 每用户在签发窗口内可创建的会话数 |
| `USER_SESSION_ISSUANCE_WINDOW_SECONDS` | `86400` | 签发窗口秒数，不超过撤销记录保留期 |
| `USER_SESSION_REVOKED_RETENTION_DAYS` | `7` | 已撤销会话的保留天数 |
| `USER_SESSION_HOURLY_ALERT_THRESHOLD` | `5000` | 每小时全站签发量的告警阈值，只告警 |
| `TLS_INSECURE_SKIP_VERIFY` | `false` | 全局跳过上游证书校验 |
| `GENERATE_DEFAULT_TOKEN` | `false` | 注册时自动创建初始 API 令牌 |

## 数据库

主库、企业用户库和日志库仅支持 PostgreSQL 9.6 及以上版本。连接地址须以 `postgres://` 或 `postgresql://` 开头，例如 `postgresql://user:password@db:5432/new-api`。用户名和密码中的 URL 特殊字符需要百分号编码。启动前先创建目标数据库，并为网关账号授予建表及迁移权限。主库地址缺失或任一已配置的地址无效时，网关无法启动。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SQL_DSN` | 必填 | PostgreSQL 主库连接地址 |
| `ORG_SQL_DSN` | 空 | [企业用户专库](./deployment.md#企业用户库)的 PostgreSQL 地址。开通或升级企业必填。库名必须与主库、日志库不同。独立连接池沿用三个 `SQL_MAX_*` 设置 |
| `LOG_SQL_DSN` | 空 | 独立 PostgreSQL 日志库连接地址。为空时与主库共用连接池 |
| `ORGANIZATION_CLICKHOUSE_URL` | 空 | 可选的企业消费日志镜像。填写独立 ClickHouse HTTP 接口地址，不含查询串或片段。建议使用 HTTPS 和专用 Basic Auth 凭据。 |
| `SQL_MAX_IDLE_CONNS` | `100` | 最大空闲连接数 |
| `SQL_MAX_OPEN_CONNS` | `1000` | 最大打开连接数 |
| `SQL_MAX_LIFETIME` | `60` | 连接最大生命周期，单位秒 |
| `LOG_SQL_MAX_IDLE_CONNS` | 继承 `SQL_MAX_IDLE_CONNS` | 独立日志库最大空闲连接数，共用池时忽略 |
| `LOG_SQL_MAX_OPEN_CONNS` | 继承 `SQL_MAX_OPEN_CONNS` | 独立日志库最大打开连接数，共用池时忽略 |
| `LOG_SQL_MAX_LIFETIME` | 继承 `SQL_MAX_LIFETIME` | 独立日志库连接最大生命周期（秒），共用池时忽略 |
| `CONSUME_LOG_LANES` | `4` | 消费明细并发写入队列数，限制为 1 至 4 |
| `CONSUME_LOG_WAIT_US` | `0` | 空闲队列首笔消费明细的合批等待目标，限制为 0 至 1000 微秒，满 32 笔提前写入 |
| `WALLET_WRITE_RECEIPTS` | `false` | 为钱包与令牌的预扣和补扣写入[交易回执](#钱包写入回执)。启用前需评估主库存储空间 |
| `SQL_SLOW_THRESHOLD_MS` | `200` | 慢查询日志阈值，单位毫秒，`0` 表示关闭 |
| `SKIP_64BIT_QUOTA_SCHEMA_CHECK` | `false` | 跳过额度列的 64 位检查 |

启用企业日志镜像时，ClickHouse 账号需有权限在默认数据库中创建表 `organization_consume_events` 和视图 `organization_consume_logs` 并写入事件。查询使用视图，按事件标识去重。日志投递可在失败后重试。企业资金对账使用 PostgreSQL 主库流水。ClickHouse 不替代 `SQL_DSN` 或 `LOG_SQL_DSN`。

### 钱包写入回执

启用 `WALLET_WRITE_RECEIPTS` 后，[钱包写入逻辑](../../model/wallet_settlement.go)在扣款事务中先写入回执，以操作阶段和服务端请求 ID 区分每笔预扣和补扣。回执持续保留，需单独规划存储和归档。

如果事务提交报错，网关会核对本批回执。全部匹配时，`usage_writes.wallet_confirmed_after_error` 增加。无法确认时，`usage_writes.wallet_uncertain` 增加，应按请求 ID 核对账目，避免重复扣款。回执只覆盖同一事务内的钱包和令牌写入，客户端重发请求会生成新的请求 ID。

## 缓存与同步

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `REDIS_CONN_STRING` | 空 | Redis 连接字符串，未设置时不使用 Redis |
| `REDIS_POOL_SIZE` | `10` | Redis 连接池大小 |
| `MEMORY_CACHE_ENABLED` | `false` | 内存缓存，仅 `true`；启用 Redis 后自动开启 |
| `SYNC_FREQUENCY` | `60` | 定期同步配置和渠道缓存的间隔，单位秒 |
| `BATCH_UPDATE_ENABLED` | `false` | 合并额度等数据库更新，仅 `true` 启用，Compose 样例已启用 |
| `BATCH_UPDATE_INTERVAL` | `5` | 批量更新间隔，单位秒，低于 1 时按 1 处理 |
| `SUBSCRIPTION_PLAN_CACHE_TTL` | `300` | 订阅套餐缓存时间，单位秒 |
| `SUBSCRIPTION_PLAN_CACHE_CAP` | `5000` | 订阅套餐缓存容量 |
| `SUBSCRIPTION_PLAN_INFO_CACHE_TTL` | `120` | 订阅套餐信息缓存时间，单位秒 |
| `SUBSCRIPTION_PLAN_INFO_CACHE_CAP` | `10000` | 订阅套餐信息缓存容量 |

## 中转

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `RELAY_TIMEOUT` | `0` | 上游请求总超时，单位秒，`0` 表示不限制 |
| `RELAY_RESPONSE_HEADER_TIMEOUT` | `1800` | 等待上游响应头的时间，单位秒，`0` 表示不限制 |
| `STREAMING_TIMEOUT` | `300` | 流式响应无数据的超时时间，单位秒 |
| `RELAY_IDLE_CONN_TIMEOUT` | `90` | 空闲连接超时，单位秒，`0` 表示不限制 |
| `RELAY_MAX_IDLE_CONNS` | `500` | 上游空闲连接总数上限 |
| `RELAY_MAX_IDLE_CONNS_PER_HOST` | `100` | 每个上游主机的空闲连接上限 |
| `RELAY_MAX_IN_FLIGHT` | `0` | 单个进程内同时处理的 HTTP 对话请求数，含 SSE 和同步结算，`0` 关闭 |
| `RELAY_MAX_STREAMS` | `0` | 单进程流式对话上限，`0` 关闭。解析请求后、心跳和预扣前检查，含重试和同步结算。超限直接返回 503。设为小于总上限的正值可限制长流占用，进入解析前仍共用总队列 |
| `RELAY_MAX_WAITING` | `0` | 进程对话并发已满时允许等待的人数，`0` 立即拒绝 |
| `RELAY_QUEUE_TIMEOUT_MS` | `0` | 进程对话队列最长等候时间，单位毫秒，`0` 立即拒绝 |
| `RELAY_MAX_IN_FLIGHT_PER_USER` | `0` | 每个用户在本进程的对话并发上限，跨令牌合计，`0` 关闭 |
| `RELAY_MAX_IN_FLIGHT_PER_CHANNEL` | `0` | 每个渠道 ID 在本进程的对话并发上限，跨 HTTP/2 分片合计，`0` 关闭 |
| `RELAY_HTTP2_PING_IDLE_TIMEOUT` | `0` | HTTP/2 连接空闲多少秒后发送 PING，`0` 表示关闭 |
| `RELAY_HTTP2_PING_TIMEOUT` | `15` | 等待 PING 应答的秒数 |
| `MAX_REQUEST_BODY_MB` | `128` | 解压后的请求体上限 |
| `ANONYMOUS_REQUEST_BODY_LIMIT_KB` | `512` | 未登录请求的请求体上限 |
| `MAX_FILE_DOWNLOAD_MB` | `64` | 网关下载单个文件的上限 |
| `STREAM_SCANNER_MAX_BUFFER_MB` | `128` | 单个流式事件的缓冲上限 |
| `IMAGE_REENCODE_CONCURRENCY` | `0` | 同时压缩的图片数，`0` 表示按可用 CPU 核数 |
| `FORCE_STREAM_OPTION` | `true` | 流式请求强制要求上游返回用量 |
| `CountToken` | `true` | 是否在本地估算输入 Token。变量名区分大小写 |
| `GET_MEDIA_TOKEN` | `true` | 是否统计图片等媒体的 Token |
| `GET_MEDIA_TOKEN_NOT_STREAM` | `false` | 非流式请求是否统计媒体 Token |
| `AZURE_DEFAULT_API_VERSION` | `2025-04-01-preview` | Azure 渠道默认 API 版本 |
| `COHERE_SAFETY_SETTING` | `NONE` | Cohere 安全模式：`NONE`、`CONTEXTUAL` 或 `STRICT` |
| `DIFY_DEBUG` | `true` | 向客户端输出 Dify 工作流和节点信息 |

上述对话并发保护仅用于 `POST /{site}/v1/chat/completions`、`POST /{site}/v1/completions` 和 `POST /{site}/v1/messages`。`{site}` 填个人站路径段或已登记的企业路径段。进程上限在鉴权前检查，只有总上限、等待人数、等待毫秒数均为正数时才排队。队列已满或等待超时返回 503。单用户、单渠道上限可独立开启，选定渠道后、预扣前检查，超限分别立即返回 429、503。重试切换渠道也会检查新渠道容量，未结算的预扣按原失败流程退还。

同一上游地址配置成多个渠道时，各渠道独立计数。以上限制不影响已在执行的结算、异步任务和 WebSocket。根管理员可通过 `GET /platform/api/performance/stats` 查看当前排队人数、拒绝次数和写入耗时，详见[性能指标解读](../architecture/relay-performance.md#如何定位线上等待)。

## 限流

企业和成员另有独立的并发、每分钟请求数（RPM）和每分钟 Token 数（TPM）限制。未单独配置时，企业默认 32 并发、240 RPM、1,000,000 TPM，成员默认 4 并发、60 RPM、200,000 TPM。每分钟用量采用滚动窗口，重启会重置进程内计数。资金预留与结算由主库事务保证，重启不清除。

以下限流按客户端 IP 计数，搜索限流按用户计数。时间窗口单位为秒。

| 开关（默认值） | 次数（默认值） | 窗口（默认值） |
| --- | --- | --- |
| `GLOBAL_API_RATE_LIMIT_ENABLE`（`true`） | `GLOBAL_API_RATE_LIMIT`（`360`） | `GLOBAL_API_RATE_LIMIT_DURATION`（`180`） |
| `GLOBAL_WEB_RATE_LIMIT_ENABLE`（`true`） | `GLOBAL_WEB_RATE_LIMIT`（`120`） | `GLOBAL_WEB_RATE_LIMIT_DURATION`（`180`） |
| `GLOBAL_STATIC_RATE_LIMIT_ENABLE`（`false`） | `GLOBAL_STATIC_RATE_LIMIT`（`1000`） | `GLOBAL_STATIC_RATE_LIMIT_DURATION`（`180`） |
| `CRITICAL_RATE_LIMIT_ENABLE`（`true`） | `CRITICAL_RATE_LIMIT`（`20`） | `CRITICAL_RATE_LIMIT_DURATION`（`1200`） |
| `SEARCH_RATE_LIMIT_ENABLE`（`true`） | `SEARCH_RATE_LIMIT`（`10`） | `SEARCH_RATE_LIMIT_DURATION`（`60`） |

## 任务与插件

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `UPDATE_TASK` | `true` | 是否轮询异步任务 |
| `TASK_TIMEOUT_MINUTES` | `4320` | 任务超时分钟数，超时后标记失败并退款，`0` 表示禁用 |
| `TASK_POLL_MAX_FAILURES` | `20` | 连续轮询失败多少次后标记失败并退款 |
| `TASK_QUERY_LIMIT` | `1000` | 每轮查询的未完成任务上限 |
| `TASK_PRICE_PATCH` | 空 | 按次计费、不乘以时长等倍率的任务模型，逗号分隔 |
| `TASK_PLUGIN_ENABLED` | `true` | 插件系统总开关的初始值，控制台中保存的设置优先 |
| `PLUGIN_MEMORY_LIMIT_MB` | `512` | 每次插件调用可分配的内存，`0` 表示不限制 |
| `PLUGIN_CONCURRENCY` | `0` | 单个插件的并发数，`0` 表示按 CPU 核数取 8–32 |
| `PLUGIN_MAX_PARKED` | `0` | 单个插件可挂起的请求数，`0` 表示取 64 和并发数 4 倍中的较大值 |
| `PLUGIN_IDLE_POOL_SIZE` | `0` | 空闲虚拟机池容量，`0` 表示与并发数相同 |
| `TASK_PLUGIN_PROTOCOL_TIMEOUT_SECONDS` | `600` | 同步协议等待任务完成的最长时间 |
| `TASK_PLUGIN_PROTOCOL_TICK_MILLISECONDS` | `2000` | 同步协议查询任务状态的间隔 |
| `TASK_PLUGIN_PROTOCOL_TICK_JITTER_MILLISECONDS` | `500` | 上述间隔的随机抖动 |
| `TASK_PLUGIN_PROTOCOL_HEARTBEAT_SECONDS` | `15` | 等待期间的心跳间隔 |

### 任务产物

以下设置在进程初始化时读取。直接运行网关时需在启动前设置进程环境变量。仓库的 Compose 配置通过 `env_file` 在容器启动前注入。匿名访问限制要求正整数，无效值回退到默认值。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `TASK_ARTIFACT_INVALID_RATE_LIMIT_PER_MINUTE` | `60` | 每个 IP 每分钟允许的无效访问次数 |
| `TASK_ARTIFACT_GLOBAL_CONCURRENCY` | `128` | 单进程匿名访问总并发上限 |
| `TASK_ARTIFACT_IP_CONCURRENCY` | `64` | 同一 IP 的匿名访问并发上限 |
| `TASK_ARTIFACT_OBJECT_CONCURRENCY` | `16` | 同一任务 ID 和产物键的匿名访问并发上限 |

`TASK_ARTIFACT_STORE_MODE` 默认为 `upstream`。本版[产物存储](../../service/task_artifact_store.go)只支持上游代理，设置 `s3` 也会回退到 `upstream`。以下参数只做[配置校验](../../setting/system_setting/task_artifact_store.go)，无需提供凭据。

- `TASK_ARTIFACT_STORE_S3_ENDPOINT`、`TASK_ARTIFACT_STORE_S3_BUCKET`、`TASK_ARTIFACT_STORE_S3_REGION`、`TASK_ARTIFACT_STORE_S3_PREFIX`、`TASK_ARTIFACT_STORE_S3_ACCESS_KEY` 和 `TASK_ARTIFACT_STORE_S3_SECRET_KEY` 默认为空。
- `TASK_ARTIFACT_STORE_S3_PRESIGN_TTL` 默认 900 秒，允许 1 至 604800 秒。

## 渠道与元数据

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CHANNEL_UPDATE_FREQUENCY` | 空 | 自动更新全部渠道余额的间隔，单位**分钟**；非整数会导致启动失败 |
| `CHANNEL_TEST_FREQUENCY` | 空 | 自动测试全部渠道的间隔，单位分钟；设置后覆盖控制台配置 |
| `CHANNEL_TEST_ENABLED` | 空 | 覆盖控制台的自动测试开关 |
| `POLLING_INTERVAL` | `0` | 逐个测试渠道或更新余额时的间隔，单位秒 |
| `CHANNEL_UPSTREAM_MODEL_UPDATE_TASK_ENABLED` | `true` | 是否定期检查上游模型列表 |
| `CHANNEL_UPSTREAM_MODEL_UPDATE_TASK_INTERVAL_MINUTES` | `30` | 上游模型列表定时任务的运行间隔，单位分钟，小于 1 时使用默认值 |
| `CHANNEL_UPSTREAM_MODEL_UPDATE_MIN_CHECK_INTERVAL_SECONDS` | `300` | 定时任务检查同一渠道的最短间隔，单位秒。负数回退到默认值，0 关闭间隔限制 |
| `ALI_ANTHROPIC_MESSAGES_MODELS` | `qwen,deepseek-v4,kimi,glm,minimax-m` | 阿里渠道处理 Claude 请求时，按逗号分隔的子串匹配上游模型名，忽略大小写。命中走原生 Messages，否则转为 Chat |
| `SYNC_UPSTREAM_BASE` | `https://basellm.github.io/llm-metadata` | 模型元数据来源 |
| `SYNC_HTTP_TIMEOUT_SECONDS` | `10` / `15` | 元数据同步超时：连接为 10 秒，整个请求为 15 秒；设置后两者使用同一值 |
| `SYNC_HTTP_RETRY` | `3` | 元数据同步尝试次数 |
| `SYNC_HTTP_MAX_MB` | `10` | 元数据响应大小上限 |

## 通知与登录

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `NOTIFY_LIMIT_COUNT` | `2` | 每个通知窗口内同类通知的次数上限 |
| `NOTIFICATION_LIMIT_DURATION_MINUTE` | `10` | 通知窗口分钟数 |
| `SMTP_STARTTLS_ENABLE` | `false` | SMTP STARTTLS 的初始值，控制台设置优先；兼容 `SMTP_STARTTLS_ENABLED` |
| `SMTP_INSECURE_SKIP_VERIFY` | `false` | 跳过 SMTP 证书校验的初始值，控制台设置优先；兼容 `SMTP_TLS_INSECURE_SKIP_VERIFY` |
| `LINUX_DO_TOKEN_ENDPOINT` | `https://connect.linux.do/oauth2/token` | LinuxDO OAuth 令牌地址 |
| `LINUX_DO_USER_ENDPOINT` | `https://connect.linux.do/api/user` | LinuxDO 用户信息地址 |

## 统计与诊断

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `GOOGLE_ANALYTICS_ID` | 空 | Google Analytics 测量 ID |
| `UMAMI_WEBSITE_ID` | 空 | Umami 网站 ID |
| `UMAMI_SCRIPT_URL` | `https://analytics.umami.is/script.js` | Umami 脚本地址 |
| `ENABLE_PPROF` | `false` | 在 `HOST` 的 8005 端口启用 pprof，仅 `true`；不要暴露到公网 |
| `PYROSCOPE_URL` | 空 | Pyroscope 地址，未设置时不启用 |
| `PYROSCOPE_APP_NAME` | `new-api` | Pyroscope 应用名 |
| `PYROSCOPE_BASIC_AUTH_USER` | 空 | Pyroscope 用户名 |
| `PYROSCOPE_BASIC_AUTH_PASSWORD` | 空 | Pyroscope 密码 |
| `PYROSCOPE_MUTEX_RATE` | `5` | 互斥锁采样率 |
| `PYROSCOPE_BLOCK_RATE` | `5` | 阻塞采样率 |
| `HOSTNAME` | `new-api` | Pyroscope 的 hostname 标签 |

## 无效变量

| 变量 | 状态 |
| --- | --- |
| `GEMINI_SAFETY_SETTING` | 程序会读取，但没有代码使用该值。请在控制台的 Gemini 设置中配置安全等级 |
| `GEMINI_VISION_MAX_IMAGE_NUM` | 代码中已不存在 |

## 命令行参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `--port` | `3000` | 监听端口，`PORT` 优先 |
| `--log-dir` | `./logs` | 日志目录 |
| `--version` | | 输出版本号后退出 |
| `--help` | | 输出帮助后退出 |

`new-api plugin` 子命令用于开发和检查任务插件，见 [pluginkit/v1.md](../../pluginkit/v1.md)。

`TEST_RELAY_POOLS` 仅由隔离测试读取，默认 `8/8`。`TEST_RELAY_PARENT_PID` 由 Linux 双进程用例内部传递，部署时无需配置。详见[测试脚本](../../scripts/README.md)。
