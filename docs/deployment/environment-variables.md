# 环境变量

1.0.0 由进程管理器按服务注入变量。各服务只读取自己的配置。使用 [Compose 安装](./deployment.md#四服务-docker-安装)时由安装脚本生成独立的 `private/<服务>.env`。手动部署可参考[变量清单](../../deploy/.env.example)。发布签名密钥不得放进运行环境。

布尔值使用 `true` 或 `false`。标注“仅 `true`”的变量只认小写的 `true`。

## 后台配置入口

超级管理员在「系统设置 → 运维 → 系统维护 → 服务配置」选择平台、个人站、企业站或模型服务。按下表搜索参数原名。选择有配置的服务后，可以分别核对部署值、后台覆盖值和待生效项。密钥和连接串只显示配置状态。不要在普通文本框内填写秘密。

1. 修改一个参数并保存，通过二次验证。可继续保存同一服务的其他修改。若版本冲突，请刷新后核对，不要直接覆盖他人修改。
2. 核对待生效项和目标服务。**重启服务**会短暂中断该服务，原站负责的结算和回执需在重启后复核。切换期间只刷新状态，未确认结果前不要重复提交。
3. 确认显示「已生效」并核对新值。启动检查失败时会恢复之前配置。可修改失败项再次保存、重启，或放弃全部待生效项。重置单项后重启会恢复该项的部署值或默认值。不要在服务升级期间重启。
4. 站点参数用 `site.` 加键名。启动时依次加载数据库设置、原站 JSON 文件、后台覆盖。已由后台接管的项要改回普通设置页维护，先重置该项并重启。首次使用 Resend 时先配置密钥、发件人并重启，再切换发送方式。

| 所属范围 | 后台入口和生效方式 |
| --- | --- |
| 模型、供应商、权限组、渠道、基准价格、注册开关 | 平台「模型服务」及系统设置。保存草稿后到「模型权限组」核对发布预览、三方回执和到期时间 |
| 个人站授权、唯一价目组、折扣、会员和优惠 | 「C 端管理」。用户归属在用户管理，计价规则在对应配置页，保存后对新请求生效 |
| 企业账号、合同、钱包、用量 | 「B 端管理」。企业站执行，合同先预览、发布，账务按原流水核对 |
| 三站邮件和 Turnstile | 目标服务的 `site.EmailProvider`、`site.ResendApiKey`、`site.ResendFrom`、`site.SMTP*`、`site.Turnstile*`。保留[文件允许的全部键](../../model/published_policy.go) |
| 个人站文件配置 | 个人站的 `site.Email*`、`site.Pay*`、`site.Epay*`、`site.Price`、`site.MinTopUp`、`site.TopupGroupRatio`、`site.GroupRatio`、`site.GroupGroupRatio`、`site.GitHub*`、`site.Stripe*`、`site.Creem*` |
| 运行参数 | 按[服务清单](../../internal/serviceconfig/catalog.go)和下文变量名在目标服务编辑。适用于语言、日志、可信代理、会话限制、密码算法、连接池、消费日志队列、缓存时长、请求及流式限制、速率、定时检查、元数据、通知和统计。日志子目录以 `--log-dir` 查找。保存后重启 |
| 渠道凭据和应急开关 | 「模型服务 → 渠道配置」在模型服务上直接更换、撤销、禁用、恢复和测试。无需重启。部署独立禁用名单仍有否决权 |
| CPR 专属传输 | 平台与模型服务各自的 `CPR_TRANSFER_PROFILES`，保存后重启对应服务。远端管理沿用「私有网关」和运维预先登记的 SSH 身份。仅类型 65 使用 |
| 安装身份与拓扑 | [标准安装器](./deployment.md#四服务-docker-安装)生成角色、站点路径、服务证书、工作目录、数据库、密钥及监听与互联配置。后台只报告绑定状态。宿主端口、证书轮换、SSH 信任清单、数据库迁移和外部代理仍由运维管理，不能从公开 HTTP 接口替换服务身份或指定任意文件 |
| 构建、测试及固定约束 | `--help`、`--version` 是单次命令。构建、测试变量和已停用的选项不参与运行配置。强制开启的安全校验、账务回执和分域禁用项不提供绕过开关 |

只需按服务设置有变化的项目。普通选项、渠道草稿和服务配置有各自的生效方式。后台删除覆盖不会删除原部署文件。备份和恢复须包含[各域状态目录](./deployment.md#在线升级)。

## 本机测试

`TEST_LOCAL_MATRIX=1` 只用于[本机隔离测试](./local-development.md#企业站验证)，默认关闭。配合 `TEST_ORGANIZATION_DATABASES=1` 和 `TEST_POSTGRES_DSN` 运行三库测试。仅使用回环地址和专用 `newapi_test`，测试账号须能创建并清理临时数据库或 schema。不要写入部署配置。

## 分域运行

先按[业务域分库](./deployment.md#业务域分库)准备空库，隔离账号、网络、日志、目录和备份。每个服务只运行一个实例。统一程序使用子命令或 `NEW_API_SERVICE` 指定角色。两者同时设置时必须一致。独立命令见下表。

| 入口 | 公网入口与凭据 | 内部连接 |
| --- | --- | --- |
| `cmd/platform` | `/platform/`，平台库、管理页面和管理会话 | 向个人、企业及模型服务发送命令或配置，不开内部入站端口 |
| `cmd/retail` | 个人前端同源代理，个人库、支付、OAuth | 接受平台命令，调用模型服务 |
| `cmd/enterprise` | 企业前端同源代理，企业业务库及 `ORG_SQL_DSN` | 接受平台命令，调用模型服务 |
| `cmd/relay` | 不提供公网入口，不设置数据库、Redis、客户登录凭据 | 接受两站授权的执行请求与平台配置，按渠道校验上游地址 |
| `cmd/domain-init` | 离线初始化命令 | 逐个传入 `platform`、`retail` 或 `enterprise`，只提供该域空库的建表账号 |

三个业务服务分别配置本域 `SQL_DSN`、可选本域 `LOG_SQL_DSN`、`HOST`、`PORT`、`TRUSTED_PROXIES`、独立随机 `SESSION_SECRET`、`SESSION_COOKIE_SECURE=true`，以及唯一的 `SESSION_COOKIE_TRUSTED_URL`。后者同时决定外部地址，只填 HTTPS 来源，如 `https://biz.example.com`，不含路径。三个域名、签名密钥及工作目录均须分开。将 `CRYPTO_SECRET` 纳入本域的独立备份。独立进程禁用 Redis、渠道内存缓存、批量记账和不安全的 TLS 跳过验证。

| 变量 | 说明 |
| --- | --- |
| `INTERNAL_CA_FILE` | 服务专用 CA 的 PEM 文件。不要使用公网 CA 集合签发内部身份 |
| `INTERNAL_CERT_FILE`、`INTERNAL_KEY_FILE` | 每进程单独的 PEM 证书链和 Ed25519 私钥。叶证书只含一个 URI SAN，为 `spiffe://new-api/platform`、`spiffe://new-api/retail`、`spiffe://new-api/enterprise` 或 `spiffe://new-api/relay`。服务端另需与访问地址匹配的 DNS 或 IP SAN，按调用方向签发 clientAuth、serverAuth 用途 |
| `INTERNAL_LISTEN` | 个人、企业、模型服务各自的私网地址及端口。内部端口不挂公网代理。使用 TLS 1.3 和 30 秒操作授权，须保持时钟同步 |
| `INTERNAL_RETAIL_URL`、`INTERNAL_ENTERPRISE_URL` | 仅平台配置，如 `https://retail.internal:4101` 和 `https://enterprise.internal:4102`，不带末尾斜线和路径 |
| `INTERNAL_RELAY_URL` | 三个业务服务均需配置，如 `https://relay.internal:4103` |
| `SITE_SETTINGS_FILE` | 可选，只读 JSON 对象。值均为字符串。各域可独立设置邮件和 Turnstile，个人站还可配置 GitHub OAuth、支付和分组。仅接受[允许的键](../../model/published_policy.go)，启动时读取，更新后重启。示例为 `{"SMTPServer":"smtp.example.com","SMTPPort":"587","SMTPStartTLSEnabled":"true"}`。限制文件读取权限 |
| `RELAY_STATE_DIR` | 模型服务的持久目录，预先创建并仅授予模型服务读写。包含配置与按域分开的最小回执。不得删除待确认回执 |
| `RELAY_DISABLED_CHANNELS_FILE` | 模型服务可选的本地紧急禁用名单。指向只读 JSON 文件，使用正整数渠道编号数组，如 `[8,12]`。空名单为 `[]`。文件限 64 KiB，已配置但缺失、过大或解析失败时拒绝所有新调用。使用同目录临时文件原子替换，无需重启 |
| `RELAY_UPSTREAM_CHANNEL_<ID>` | 模型服务按渠道读取 JSON 凭据，如 `RELAY_UPSTREAM_CHANNEL_8`。`base_url` 须与平台发布的实际地址逐字一致，平台留空时也须填入该类型的默认地址。仅在后台接管前作为回退来源。通过环境轮换时重建容器并核对[配置状态](#渠道和回执) |
| `NEW_API_WEB_TARGET` | 构建变量，`bun run build:customer` 自动设为 `customer`。客户静态产物不放入管理服务的内嵌目录 |

### 本地构建和接入

先在 `web` 目录执行 `bun install --frozen-lockfile`、`bun run build`、`bun run build:customer`。在仓库根目录执行 `go build -o ./build/ ./cmd/...`。仅平台链接 `web/dist` 控制台，客户前端服务器分别部署 `web/customer-dist`。保留原始路径和编码，参考[客户代理示例](../../deploy/customer-site.conf.example)。客户页面向本站 `GET /{site}/api/site/bootstrap` 取站点配置，未知路径及未登记企业拒绝加载。模型客户端把 `/{site}/v1` 作为 Base URL。前端主机、反向代理及内网路由需另行部署。

首次仅向安装人员开放平台，引导创建超级管理员，进入安全设置完成二次验证和邮箱绑定。用平台维护渠道草稿和模型组。在[渠道编辑页](../guides/channel-settings.md)把上游凭据交给模型服务。超级管理员在模型组页核对版本、定价与允许的渠道后确认发布，在三方回执均已生效后再开放客户调用。发布前请预演企业合同和关键模型的可用性。快照有效期为 **24 小时**，到期前须再次发布。不同版本、过期配置及未知执行结果均禁止自动重发。

`GET /platform/api/option/publication` 返回草稿、摘要、最新版本及分发状态。查询参数 `rollback_to` 可指定需要恢复的历史版本。向同一路径 POST 预览中的 `expected_version`、`checksum` 和可选 `rollback_to`，使用与请求正文绑定的 `publish_policy` 二次验证凭据。回退产生更高版本。最新版本每五秒重送未确认事件。无法联系接收方时，平台无法保证立即撤销其旧授权。紧急停用时可在渠道编辑页禁用，模型服务失联时使用独立的本地禁用名单。申请方案和执行前均会核对名单，历史版本回退也不能解除禁用。未配置名单时隔离上游或停止执行。确认新版本一致后再放行。已发送的请求仍需核对用量。

### 渠道和回执

执行端使用原有渠道适配器。先保存渠道类型、地址和模型，再在编辑页提供凭据，最后在权限组关联渠道并发布。旧部署仍可按以下格式注入凭据。类型 1 可省略 `type`，其他类型须明确指定。CPR 示例中 `cpr_profile` 须与渠道设置及本地可用配置一致。平台和模型服务仍可分别通过 `CPR_TRANSFER_PROFILES_FILE` 读取部署清单。改用后台时，在两端分别填写完整的 `CPR_TRANSFER_PROFILES` JSON，沿用[清单结构](../../deploy/cpr-profiles.example.json)，将 `ca_file`、`cert_file`、`key_file` 改为 `ca_pem`、`cert_pem`、`key_pem` 并填写对应的 PEM 内容，换行使用 JSON 转义。每端使用各自的身份。核对别名和私网目标后重启，未列出的别名不会从旧文件补入。客户站无需此项。示例只展示字段，凭据需另行注入。

```dotenv
RELAY_UPSTREAM_CHANNEL_8='{"type":1,"base_url":"https://api.openai.com","keys":["<key-1>","<key-2>"],"multi_key_mode":"polling","disabled":[1]}'
RELAY_UPSTREAM_CHANNEL_9='{"type":65,"base_url":"https://gateway.example.org","key":"<key>","cpr_profile":"west"}'
```

`key` 与 `keys` 二选一。`disabled` 为从零开始的密钥下标。自定义渠道的额外目标须加入 `allowed_origins`。自建明文 HTTP 仅在明确指定 `allow_http:true` 后可用。生产上游优先使用 HTTPS。配置及凭据不匹配、版本过期、渠道被本地禁用时停止执行。

列表、授权、预留和结算均在原站。按域监控数据库连接、`shared_relay_attempts`、企业预留余额、日志积压和回执目录空间。结果不明时按尝试号、原站流水和上游任务号核查。缺少用量或计价输入时不得直接退款或重发。真实回调、代理、额度峰值、故障和同批恢复须在目标环境验收。

## 必须关注

首次安装只支持[空库安装](./deployment.md#业务域分库)。禁止携带旧版 `PLATFORM_SQL_DSN`、`RETAIL_SQL_DSN`、`ENTERPRISE_SQL_DSN`。初始化账号与运行账号分开，安装后只给服务提供运行凭据。默认 Compose 通过各自的 `env_file` 和 `environment` 注入环境，后者优先。修改环境变量后需重建对应容器。

平台安装入口为 `/platform/`，健康检查为 `GET /platform/api/status`。个人站默认入口为 `/retail/`，个人 OpenAI Base URL 为 `https://user.example.com/retail/v1`。更换域名时同步调整客户端、OAuth 和支付回调，核对[站点入口和健康检查](./deployment.md#站点入口和健康检查)。

## 服务

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CPR_TRANSFER_PROFILES_FILE` | 空 | [独立 CPR 渠道](../guides/channel-settings.md#独立-cpr-渠道)的只读 JSON 配置清单。专属传输仅用于类型 65，不改变其他渠道的请求限制。[远程 Rust 网关管理](./deployment.md#远程-rust-网关)也会核对这份清单，另需只读 SSH 清单。远端的 `RUNTIME_DIRECTORY` 由 systemd 用户服务设置，无需在应用环境中配置 |
| `NEW_API_SERVICE` | 空 | 统一程序的运行角色，取 `platform`、`retail`、`enterprise` 或 `relay`。未设置时必须显式传入子命令 |
| `HOST` | 空 | 平台、个人和企业的公开监听地址，空表示所有网卡 |
| `PORT` | `3000` | 监听端口，优先于 `--port` |
| `RETAIL_SITE_PATH` | `retail` | 初始化三个业务域时使用相同的个人站路径段，不带斜杠。后续若显式设置，须与登记值一致。`retail` 和 `platform` 始终保留，企业不能占用 |
| `SHUTDOWN_TIMEOUT_SECONDS` | `120` | 收到停止信号后等待 HTTP 请求结束的秒数。还需为后台任务、邮件、退款等清理工作预留时间，默认 Compose 停止宽限期为 210 秒 |
| `DEFAULT_LANGUAGE` | `en` | 日志语言，以及对方未指定语言时的消息和邮件语言：`en` 或 `zh-CN` |
| `GIN_MODE` | `release` | 服务入口固定使用发布模式 |
| `DEBUG` | `false` | 业务服务调试日志，仅 `true`。模型服务禁止启用 |
| `ERROR_LOG_ENABLED` | `false` | 记录并展示错误日志 |

## 会话与安全

详见[用户鉴权与登录会话](../architecture/authentication.md)。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SESSION_SECRET` | 业务服务必填 | 每站独立的随机鉴权密钥，重建容器时保持不变。设为 `random_string` 时拒绝启动 |
| `CRYPTO_SECRET` | 同 `SESSION_SECRET` | 缓存键摘要等用途的密钥，安装器为各站单独生成 |
| `SESSION_COOKIE_SECURE` | 业务服务须为 `true` | 启用 Secure Refresh Cookie 和来源校验。开发环境也需准备 HTTPS 来源 |
| `SESSION_COOKIE_TRUSTED_URL` | 业务服务必填 | 仅填本站唯一的 HTTPS Origin，包括协议、主机和可选端口。不要附加站点路径或其他来源 |
| `TRUSTED_PROXIES` | 回环与私网地址 | 可信反向代理的 IP/CIDR，或 `none` |
| `TRUSTED_REDIRECT_DOMAINS` | 空 | 支付回跳地址允许的域名，包含子域名，逗号分隔 |
| `PASSWORD_LOGIN_ENCRYPTION_ENABLED` | `false` | 加密登录请求中的密码，不能替代 HTTPS |
| `ACCOUNT_PASSWORD_HASH_ALGORITHM` | `argon2id` | 新密码的哈希算法：`argon2id` 或 `bcrypt` |
| `USER_SESSION_ACTIVE_LIMIT` | `50` | 每用户活跃会话上限 |
| `USER_SESSION_ISSUANCE_LIMIT` | `100` | 每用户在签发窗口内可创建的会话数 |
| `USER_SESSION_ISSUANCE_WINDOW_SECONDS` | `86400` | 签发窗口秒数，不超过撤销记录保留期 |
| `USER_SESSION_REVOKED_RETENTION_DAYS` | `7` | 已撤销会话的保留天数 |
| `USER_SESSION_HOURLY_ALERT_THRESHOLD` | `5000` | 每小时全站签发量的告警阈值，只告警 |
| `TLS_INSECURE_SKIP_VERIFY` | `false` | 四个服务均拒绝以 `true` 启动 |
| `GENERATE_DEFAULT_TOKEN` | `false` | 注册时自动创建初始 API 令牌 |

## 数据库

主库、企业用户库和日志库仅支持 PostgreSQL 9.6 及以上版本。连接地址须以 `postgres://` 或 `postgresql://` 开头，例如 `postgresql://user:password@db:5432/new-api`。用户名和密码中的 URL 特殊字符需要百分号编码。启动前先创建目标数据库，仅向初始化账号授予建表权限。主库地址缺失或任一已配置的地址无效时，网关无法启动。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SQL_DSN` | 业务服务必填 | 当前域的 PostgreSQL 主库地址。模型服务禁止设置数据库连接 |
| `ORG_SQL_DSN` | 空 | [企业用户专库](./deployment.md#企业用户库)的 PostgreSQL 地址。仅企业服务及其初始化命令设置，且必填。库名必须与主库、日志库不同。独立连接池沿用三个 `SQL_MAX_*` 设置 |
| `LOG_SQL_DSN` | 空 | 当前域独立的 PostgreSQL 日志库地址。为空时与主库共用连接池。初始化后不可直接切换模式或更换为未配对的库 |
| `ORGANIZATION_CLICKHOUSE_URL` | 空 | 可选的企业消费日志镜像。填写独立 ClickHouse HTTP 接口地址，不含查询串或片段。建议使用 HTTPS 和专用 Basic Auth 凭据。 |
| `SQL_MAX_IDLE_CONNS` | `100` | 最大空闲连接数 |
| `SQL_MAX_OPEN_CONNS` | `1000` | 最大打开连接数 |
| `SQL_MAX_LIFETIME` | `60` | 连接最大生命周期，单位秒 |
| `LOG_SQL_MAX_IDLE_CONNS` | 继承 `SQL_MAX_IDLE_CONNS` | 独立日志库最大空闲连接数，共用池时忽略 |
| `LOG_SQL_MAX_OPEN_CONNS` | 继承 `SQL_MAX_OPEN_CONNS` | 独立日志库最大打开连接数，共用池时忽略 |
| `LOG_SQL_MAX_LIFETIME` | 继承 `SQL_MAX_LIFETIME` | 独立日志库连接最大生命周期（秒），共用池时忽略 |
| `CONSUME_LOG_LANES` | `4` | 消费明细并发写入队列数，限制为 1 至 4 |
| `CONSUME_LOG_WAIT_US` | `0` | 空闲队列首笔消费明细的合批等待目标，限制为 0 至 1000 微秒，满 32 笔提前写入 |
| `WALLET_WRITE_RECEIPTS` | 强制开启 | 业务服务为钱包与令牌的预扣和补扣写入[交易回执](#钱包写入回执)，设置为 `false` 也无法关闭 |
| `SQL_SLOW_THRESHOLD_MS` | `200` | 慢查询日志阈值，单位毫秒，`0` 表示关闭 |
| `SKIP_64BIT_QUOTA_SCHEMA_CHECK` | `false` | 跳过额度列的 64 位检查 |

启用企业日志镜像时，ClickHouse 账号需有权限在默认数据库中创建表 `organization_consume_events` 和视图 `organization_consume_logs` 并写入事件。查询使用视图，按事件标识去重。日志投递可在失败后重试。企业资金对账使用 PostgreSQL 主库流水。ClickHouse 不替代 `SQL_DSN` 或 `LOG_SQL_DSN`。

### 钱包写入回执

[业务服务启动时](../../internal/siteapp/run.go)强制开启回执。[钱包写入逻辑](../../model/wallet_settlement.go)在扣款事务中先写入回执，以操作阶段和服务端请求 ID 区分每笔预扣和补扣。回执持续保留，需单独规划存储和归档。

如果事务提交报错，网关会核对本批回执。全部匹配时，`usage_writes.wallet_confirmed_after_error` 增加。无法确认时，`usage_writes.wallet_uncertain` 增加，应按请求 ID 核对账目，避免重复扣款。回执只覆盖同一事务内的钱包和令牌写入，客户端重发请求会生成新的请求 ID。

## 缓存与同步

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `REDIS_CONN_STRING` | 空 | 四个服务均拒绝非空值。`REDIS_POOL_SIZE` 不生效 |
| `MEMORY_CACHE_ENABLED` | `false` | 服务启动时强制禁用渠道内存缓存 |
| `SYNC_FREQUENCY` | `60` | 旧缓存同步间隔，单位秒。分域配置发布和回执重送不使用这个间隔 |
| `BATCH_UPDATE_ENABLED` | `false` | 业务服务拒绝开启批量记账，`BATCH_UPDATE_INTERVAL` 不生效 |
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

## Midjourney

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `UPDATE_TASK` | `true` | 是否轮询 Midjourney 任务 |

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

以下统计脚本只注入[平台控制台](../../internal/siteapp/analytics.go)。四服务入口未启动旧版 pprof 或 Pyroscope，`ENABLE_PPROF`、`PYROSCOPE_*` 不生效。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `GOOGLE_ANALYTICS_ID` | 空 | Google Analytics 测量 ID |
| `UMAMI_WEBSITE_ID` | 空 | Umami 网站 ID |
| `UMAMI_SCRIPT_URL` | `https://analytics.umami.is/script.js` | Umami 脚本地址 |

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


`TEST_RELAY_POOLS` 仅由隔离测试读取，默认 `8/8`。`TEST_RELAY_PARENT_PID` 由 Linux 双进程用例内部传递，部署时无需配置。详见[测试脚本](../../scripts/README.md)。
