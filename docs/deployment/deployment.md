# 部署指南

服务端只发布 Linux amd64 版本。全部配置见[环境变量](./environment-variables.md)。

## Docker

每套数据只运行一个网关容器。上游 `calciumion/new-api` 来自 [QuantumNous/new-api](https://github.com/QuantumNous/new-api)，不含本仓库的[定制特性](../architecture/fork-features.md)。已有定制数据的部署请使用本仓库的镜像。

首次安装需要 Docker Compose v2、OpenSSL、curl 和 sha256sum。在空目录运行以下命令。安装脚本从[本仓库 Releases](https://github.com/Victor-Tau/new-api/releases)下载固定镜像摘要的 Compose 文件，生成独立的随机密码，启动 PostgreSQL 和 Redis。Compose 用 `POSTGRES_PASSWORD` 为网关设置必填的 `SQL_DSN`，待 PostgreSQL 就绪后启动网关。已有安装不会被覆盖。

```sh
curl -fLO https://github.com/Victor-Tau/new-api/releases/latest/download/install.sh
sh install.sh
docker compose logs -f new-api
```

如果无法拉取 GHCR 镜像，脚本会从同一版本的 GitHub Release 下载网关镜像包，验证 SHA-256 后用 `docker load` 导入。PostgreSQL 和 Redis 镜像仍需从 Docker Hub 拉取或提前导入。

也可以下载 Release 中的 `new-api-docker-<tag>-linux-amd64.tar.gz` 和同名 `.sha256` 文件，自行导入网关镜像。以下以 v0.2.0 为例。

```sh
sha256sum -c new-api-docker-v0.2.0-linux-amd64.tar.gz.sha256
docker load -i new-api-docker-v0.2.0-linux-amd64.tar.gz
```

将 Compose 文件中网关的 `image` 设为 `ghcr.io/victor-tau/new-api:v0.2.0`，已有部署请按下方迁移说明操作。

打开 `http://localhost:3000` 完成初始化。首次访问前请限制端口来源。生产环境使用 HTTPS，配置 `SESSION_COOKIE_SECURE=true` 和 `SESSION_COOKIE_TRUSTED_URL`。保留 `.env`、`data/`、`logs/`、`updates/` 和数据库卷。不要执行 `docker compose down -v`。

也可以使用仓库的 [docker-compose.yml](../../docker-compose.yml)。在同目录的 `.env` 中设置 `SESSION_SECRET`、`POSTGRES_PASSWORD` 和 `REDIS_PASSWORD`，各使用一个独立的随机十六进制字符串，再运行 `docker compose up -d`。该样例跟随稳定版镜像。

主库和独立日志库均只支持 PostgreSQL。使用外部主库时，先创建数据库，在 `.env` 中设置 `SQL_DSN`。移除网关 `environment` 中的内置 `SQL_DSN` 行及 `depends_on` 中的 `postgres` 项，再移除内置 `postgres` 服务，保留已有数据卷。默认日志与主库共用连接池。如要分开存储，先创建独立的日志库，再在 `.env` 中设置 `LOG_SQL_DSN`。两个地址都须以 `postgres://` 或 `postgresql://` 开头，详见[数据库配置](./environment-variables.md#数据库)。

### 从旧版迁移

**升级前确认主库和独立日志库均已使用 PostgreSQL。** 使用其他数据库的旧实例需要先停写、备份并导出数据，在隔离环境迁入 PostgreSQL，校验记录数量、主键序列、用户余额、渠道配置和历史日志。网关的自动迁移只处理表结构，无法跨数据库搬运数据。切换连接后若意外看到初始化向导，请停服核对连接目标，避免在空库重新初始化。保留旧库和备份，直到确认迁移成功。

升级到 v0.2.1 时，先暂停新请求，等待在途请求结束。已启用批量更新的旧版应确认最后一批记账成功后再停机。在 Compose 的 `new-api` 服务中设置 `stop_grace_period: 180s`，如调大了 `SHUTDOWN_TIMEOUT_SECONDS`，请在该值之外为任务结束、退款和最终写库额外预留至少 50 秒。新订单保存精确到账额度，旧版无法正确处理部分新订单，回退前请核对待支付订单。

1. 备份数据库、日志库、数据目录、配置以及密钥，停掉旧服务。保留原来的 `SESSION_SECRET`、`CRYPTO_SECRET` 和已验证的 PostgreSQL 连接配置。既有 PostgreSQL 卷使用初始化时的密码，修改环境变量不会重置它。
2. 使用带签名的发布镜像，保留原来的数据挂载和 Compose 项目名，新增可写、允许执行文件的 `./updates:/updates`。
3. 移除旧的节点与版本覆盖设置，保留镜像入口，执行 `docker compose up -d`。启动会自动迁移数据库。核对版本、登录、余额和日志后再开放流量。历史实例记录和旧列保留在数据库中。

### 在线升级

管理员点击顶栏版本号可查看当前版本、最新正式版、构建、部署方式和发布说明。服务端从本仓库最近 100 条公开发布记录中选择与运行版本同一主版本、发布文件完整的最新正式版，缓存一分钟。即使当前运行预发布版，在线更新也只提供更高的正式版。旧版已下载但尚未重启的预发布包不再作为更新目标。

弹窗先验证目标版本的签名清单。如果当前版本低于最低要求，或发布者未确认数据库支持回退，弹窗会提示使用 Docker 镜像升级。

超级管理员点击“下载更新”并完成二次验证。服务端重新核对目标，验证 Ed25519 签名、平台、最低版本和 SHA-256，下载期间原服务继续运行。弹窗显示下载进度和各阶段的时间，关闭后可重新打开查看。备份数据库后点击“重启服务”，确认目标并再次验证。服务等待请求结束，重启期间短暂不可用。新版本完成迁移、数据库连通检查和端口绑定后，页面确认操作编号与运行版本并自动刷新。

启动进程在镜像中，应用及内嵌前端以 `new-api-<tag>` 发布，附 `checksums-linux.txt`。更新写入 `/updates`，容器重建后重新校验并加载。无需挂载 Docker 套接字。镜像版本高于卷内运行版本时优先使用镜像。每次[服务端远程编译](./local-development.md#远程编译与发布)通过校验与签名后，工作流直接发布新版 GitHub Release。

### 恢复

新进程在确认就绪前退出或三分钟内未就绪，启动进程会尝试恢复旧应用。可从弹窗手动切回上一个版本。两种方式都不会还原数据库。若新版本要求更高的最低版本、数据库不支持回退或需要更新基础镜像，请按发布说明手动更新 Compose 镜像摘要。遇到启动失败，先查看 `docker compose logs new-api`，停服后保留更新目录副本，再使用对应镜像和匹配的数据库备份恢复。

v0.2.0 和 v0.2.1 可直接在线升级至 v0.2.2。从 v0.2.0 升级前，按上文暂停新请求并等待批量记账完成。新进程在确认就绪后才开始接受请求，启动失败时不会产生新充值订单。

从 v0.2.2 手动回退至 v0.2.0 时，系统按旧版启动时读取的额度换算倍率检查待支付订单。旧版无法准确处理的小数充值、倍率变更导致到账额度不符的订单、Creem 待支付订单及无法确认入账额度的订单会阻止回退。请在当前版本核实支付平台的实际结果，等待回调或对已确认付款的订单补单。不要为解除限制将未付款订单标为成功。核对通过后，新建充值订单和修改换算倍率会暂停至进程退出。回退后，在原有订单全部处理完毕前不要修改换算倍率。直接替换镜像不会执行此检查。

### 维护者发布

版本记录在 [release/version.json](../../release/version.json)。首次发版在受控环境生成一次 Ed25519 私钥（`openssl genpkey -algorithm ED25519`），将 PEM 保存为 GitHub Actions 的 `RELEASE_SIGNING_KEY`，安全备份并长期复用。私钥不进入仓库或容器。确保 GHCR 软件包与 GitHub Releases 均公开可读。

在最新的 main 上先执行 `scripts/publish --check v0.2.0`，确认后执行 `scripts/publish v0.2.0`。脚本归档更新日志，创建提交和标签并原子推送。只有确认对应数据库版本区间内旧应用可以读取迁移后的数据，才添加 `--rollback-safe` 开放在线安装。默认最低版本为上一次发版，可通过 `--minimum-version v0.2.0` 指定。未声明兼容的版本只能通过 Docker 镜像升级。

每次服务端远程编译必须直接发布新版本。[发布工作流](../../.github/workflows/release.yml)只编译一次应用，使用同一个二进制制作 Linux amd64 镜像和在线更新包。校验版本、校验和及签名后，工作流自动创建 GitHub Release，上传安装包和固定镜像摘要的 Compose 配置。只有正式版推进 latest。更换签名密钥后需要先手动更换镜像。

## 反向代理

- 关闭响应缓冲，否则流式输出会延迟。
- 转发 WebSocket 升级请求，Realtime 和 Responses WebSocket 依赖它。
- 读取超时应大于 `STREAMING_TIMEOUT`（默认 300 秒）。
- 设置 `TRUSTED_PROXIES` 为代理自身的地址，规则见[可信代理与 IP 限流](../architecture/authentication.md#可信代理与-ip-限流)。
