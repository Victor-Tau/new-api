# 部署指南

1.0.0 使用[四服务 Docker 安装](#四服务-docker-安装)。运行参数见[环境变量](./environment-variables.md)。服务端发布目标为 Linux amd64。

## 四服务 Docker 安装

1.0.0 只支持全新数据库。保留原版数据与配置的独立备份，禁止把旧数据卷、旧连接或整份旧环境文件交给新进程。安装需要 Linux amd64、Docker Compose v2（支持 `up --wait`）、Bash、支持 Ed25519 的 OpenSSL 和已核实的 1.0.0 镜像。示例使用本地镜像名 `new-api:1.0.0`，也可换成已核实的完整镜像摘要。

使用 Release 时下载同一版本的 `install.sh` 和 `new-api-customer-<版本>.tar.gz`，核对发布资产和校验值。运行 `sh install.sh /srv/new-api-1 https://admin.example.com https://user.example.com https://biz.example.com`。安装器验证固定的 Compose 清单并使用该版本的镜像摘要，拉取失败时核对离线镜像包。客户静态包包含 `customer-dist/` 和代理配置示例，只部署在个人、企业前端。

从源码部署时，在仓库根目录运行[安装脚本](../../scripts/domain-stack)。最后三个参数依次为平台、个人、企业的独立 HTTPS 来源，用小写域名，不含路径或尾斜杠。目标目录须尚不存在并位于仓库外。

```bash
scripts/domain-stack init /srv/new-api-1 new-api:1.0.0 \
  https://admin.example.com https://user.example.com https://biz.example.com
cd /srv/new-api-1
docker compose ps
curl -fsS http://127.0.0.1:3000/platform/api/status
curl -fsS http://127.0.0.1:3001/retail/api/site/bootstrap
```

需要预先调整端口或个人路径时，将 `init` 换成 `prepare`，修改新目录下 `.env` 的 `PLATFORM_PORT`、`RETAIL_PORT`、`ENTERPRISE_PORT` 或 `RETAIL_SITE_PATH`，再从仓库根目录执行 `scripts/domain-stack bootstrap /srv/new-api-1`。保留随机生成的项目名，避免误用其他安装的数据卷。安装程序先核对镜像版本，再启动四个独立的 PostgreSQL 实例，依次执行 `new-api domain-init platform`、`retail` 和 `enterprise` 的初始化命令，并为每个数据库创建受限运行账号。初始化只执行一次。若中途失败，先检查日志和卷状态，保留已有数据和标识，重新准备空库。

[Compose 清单](../../docker-compose.yml)仅把三个公开服务的端口映射到宿主机回环。平台默认为 3000，个人为 3001，企业为 3002。数据库和模型服务不发布端口。先限制管理入口来源，经 HTTPS 访问 `/platform/` 完成初始化。两台外部前端按[客户代理示例](../../deploy/customer-site.conf.example)配置同源转发，远程部署时通过受保护的代理或隧道连接对应的回环端口。保留路径首段、原始编码和 Origin。企业开户后再用实际路径检查企业站。

- 每个服务只读取自己的 `private/<服务>.env` 和专属证书目录。站点的 `private/<服务>/settings.json` 用于独立邮件、支付等配置。部署方需要按实际代理地址收紧代理信任范围。
- 仅在 `private/relay.env` 中为各渠道添加 `RELAY_UPSTREAM_CHANNEL_<编号>`，例如 `RELAY_UPSTREAM_CHANNEL_1='{"base_url":"https://api.openai.com","key":"替换为实际密钥"}'`。保持上游地址和平台渠道配置完全一致。修改后运行 `docker compose up -d --force-recreate relay`，再在平台发布配置，确认三个订阅方均已回执。紧急禁用编号写在 `private/relay/disabled-channels.json` 数组中。
- 服务证书有效期为 365 天，使用独立 CA、Ed25519、对应服务 DNS 名和 `spiffe://new-api/<服务>` 身份。到期前安排轮换，签发私钥 `private/admin/ca.key` 离线保管。限制整个安装目录、Docker 管理权限和备份的访问，避免输出含凭据的完整 Compose 配置。
- 常规启动在安装目录执行 `docker compose up -d`。停写后备份数据库卷、`.env`、`private/` 和 `state/`。企业两库保持同一恢复点，模型服务的 `state/relay/` 包含未确认回执。恢复前核对配对和资金记录，禁止删除归属标识、复用其他站点的数据或执行会删除卷的销毁操作。

## 业务域分库

手动部署也需要四个独立空库。平台、个人和企业进程分别使用自己的 `SQL_DSN`，企业进程另持有企业资料库的 `ORG_SQL_DSN`。可选的 `LOG_SQL_DSN` 也需每个域独享。使用各自的建表账号和独立环境依次运行 `new-api domain-init platform`、`new-api domain-init retail` 和 `new-api domain-init enterprise`。随后改用受限账号，分别运行 `new-api platform`、`new-api retail`、`new-api enterprise` 和 `new-api relay`。权限、证书和启动检查可参考[安装脚本](../../scripts/domain-stack)。

### 企业用户库

企业业务库保存企业、成员、权限和账本，企业资料库只存用户资料版本。开户与资料变更由企业服务写入。两库必须使用不同库名，按同一批次初始化和恢复。配对或有效版本检查失败时，先隔离写入并核对备份。禁止手工删除配对记录或拿空库顶替。

### 请求日志

平台「请求日志」默认合并当前管理员获准查看的全部用户。来源可选个人站或企业站。查询某位同名员工时，先选择企业站并填写企业编号，再输入用户名或请求编号。来源缺失时页面给出提醒，统计仅含可用来源。导出须等到全部选定站点可用。各站独立设置保留和备份策略。企业日志由流水投递，核对未到账费用时以原站账本为准。

### 分域切换验收

在隔离环境使用两家企业、同名个人用户、独立管理员和测试订单。按下表记录请求编号、执行次数、配置版本、资金差额和审计编号。仓库测试只验证对应行为，仍需在目标环境复核第三列。跨域泄露、有效资料缺失、资金差异、重复入账或无法恢复时停止切换。

| 检查项 | 仓库中的验证入口 | 在目标环境核对 |
| --- | --- | --- |
| 01 库配对 | [企业资料](../../model/organization_user_test.go)、[分库](../../model/domain_database_test.go) | 缺库、同名和错误配对均拒绝，原标识不变 |
| 02 管理身份 | [管理接口](../../internal/management/management_test.go) | 管理员完成二次验证，不能登录客户站或申请客户密钥，个人列表、搜索、统计、导出均排除管理员 |
| 03 运行权限 | [数据库归属](../../model/domain_database_test.go)、[服务身份](../../internal/mesh/mesh_test.go) | 分别使用运行角色核验数据库、网络、文件、队列和备份权限，模型服务没有客户凭据 |
| 04 跨站请求 | [站点路由](../../router/site_test.go)、[模型执行](../../router/shared_relay_test.go) | 交换会话、密钥及路径后，不能读取、续期、预留或调用上游 |
| 05 前端隔离 | [客户入口](../../web/src/lib/__tests__/customer-site.test.ts)、[四进程](../../internal/siteapp/process_test.go) | 经两台外部代理验证登录、刷新、SSE、支付和 OAuth 回调，直访后端页面及未知 API 返回 404 |
| 06 管理权限 | [受限命令](../../internal/management/management_test.go) | 只读角色可查已暂停企业，充值被拒。同号重送只执行一次，内容冲突被拒 |
| 07 资料生效 | [资料版本](../../model/organization_user_test.go) | 主体提交失败后重启，未提交版本不能登录，有效版本仍可读 |
| 08 授权与价格 | [合同](../../model/organization_contract_test.go)、[配置](../../internal/publication/publication_test.go)、[禁用](../../internal/sharedrelay/server_test.go) | 撤权、紧急禁用、缺失锁价快照时拒绝执行，历史账务保留原价 |
| 09 并发资金 | [企业额度](../../model/organization_charge_test.go)、[重复回执](../../model/shared_relay_test.go) | 只够一次预留时只有一笔成功，钱包、成员周期、密钥和流水一致 |
| 10 中断与任务 | [断流与重放](../../router/shared_relay_test.go) | 不确定用量保留待核对。异步与实时协议分别验证超时、跨月、重复与乱序事件 |
| 11 单站故障 | [进程重启与补投](../../internal/siteapp/process_test.go) | 分别断开个人库、企业资料库和模型服务，核对另一站可用性、账单查询与未决记录 |
| 12 成对恢复 | [分库重启](../../model/domain_database_test.go)、[结算补收](../../router/shared_relay_test.go) | 同批恢复企业两库，连续重启两次并重放未确认事件。核对资料、余额、预留、流水、订单和任务，记录恢复点及耗时 |

## 反向代理

- 用同一条规则将所有站点的原始请求路径和查询串透传给网关。例如 Nginx 在 `location /` 内使用不带 URI 部分的 `proxy_pass http://new_api;`，其中 `new_api` 为自行定义的网关上游。不要预先剥离前缀、二次解码、合并路径段或把未知接口改写为首页。保留浏览器的 Host 和 Origin，并正确传递 HTTPS 协议与客户端地址。
- 控制台 HTML 内含当前站点信息。不要跨路径缓存首页或授权响应，静态资源也须保留站点前缀。代理不得把 Cookie Path 统一重写为 `/`。三个站点使用独立来源，禁止在这些来源托管租户提供的脚本。
- 在代理外侧验证中文企业路径、等价的 UTF-8 百分号编码、深层刷新和下载。非法路径应被拒绝，未知站点和未开放 API 返回 404。独立 CPR 源服务使用自己的协议路径，勿把控制台前缀转发给上游。

- 关闭响应缓冲，否则流式输出会延迟。
- 转发 WebSocket 升级请求，Realtime 和 Responses WebSocket 依赖它。
- 读取超时应大于 `STREAMING_TIMEOUT`（默认 300 秒）。
- 设置 `TRUSTED_PROXIES` 为代理自身的地址，规则见[可信代理与 IP 限流](../architecture/authentication.md#可信代理与-ip-限流)。



## 0.8 及以前版本的运维存档

以下单网关命令只供维护旧版部署。新安装请使用上方的四服务流程。

### Docker

每套数据只运行一个网关容器。上游 `calciumion/new-api` 来自 [QuantumNous/new-api](https://github.com/QuantumNous/new-api)，不含本仓库的[定制特性](../architecture/fork-features.md)。已有定制数据的部署请使用本仓库的镜像。

首次安装需要 Docker Compose v2、OpenSSL、curl 和 sha256sum。在空目录运行以下命令。安装脚本从[本仓库 Releases](https://github.com/Victor-Tau/new-api/releases)下载固定镜像摘要的 Compose 文件，生成独立的随机密码，启动 PostgreSQL 和 Redis。Compose 用 `POSTGRES_PASSWORD` 为网关设置必填的 `SQL_DSN`，待 PostgreSQL 就绪后启动网关。已有安装不会被覆盖。

```sh
curl -fLO https://github.com/Victor-Tau/new-api/releases/latest/download/install.sh
sh install.sh
docker compose logs -f new-api
```

如果无法拉取 GHCR 镜像，脚本会从同一版本的 GitHub Release 下载网关镜像包，验证 SHA-256 后用 `docker load` 导入。PostgreSQL 和 Redis 镜像仍需从 Docker Hub 拉取或提前导入。

也可以下载 Release 中的 `new-api-docker-<tag>-linux-amd64.tar.gz` 和同名 `.sha256` 文件，自行导入网关镜像。将下例的标签替换为所下载的版本。

```sh
tag=v0.5.5
archive="new-api-docker-$tag-linux-amd64.tar.gz"
sha256sum -c "$archive.sha256" && docker load -i "$archive"
```

将 Compose 文件中网关的 `image` 设为导入的镜像标签，例如 `ghcr.io/victor-tau/new-api:v0.5.5`。已有部署请按下方迁移说明操作。

先限制网关端口和初始化入口的访问来源。打开 `http://localhost:3000/platform/` 完成初始化，向导使用 `GET` 和 `POST /platform/api/setup`。生产环境通过 HTTPS 访问，配置 `SESSION_COOKIE_SECURE=true` 和 `SESSION_COOKIE_TRUSTED_URL=https://example.com`，将示例域名换成实际站点域名。保留 `.env`、`data/`、`logs/`、`updates/` 和数据库卷。不要执行 `docker compose down -v`。

也可以使用仓库的 [docker-compose.yml](../../docker-compose.yml)。在同目录的 `.env` 中设置 `SESSION_SECRET`、`POSTGRES_PASSWORD` 和 `REDIS_PASSWORD`，各使用一个独立的随机十六进制字符串，再运行 `docker compose up -d`。该样例跟随稳定版镜像。

主库和独立日志库均只支持 PostgreSQL。使用外部主库时，先创建数据库，在 `.env` 中设置 `SQL_DSN`。移除网关 `environment` 中的内置 `SQL_DSN` 行及 `depends_on` 中的 `postgres` 项，再移除内置 `postgres` 服务，保留已有数据卷。默认日志与主库共用连接池。如要分开存储，先创建独立的日志库，再在 `.env` 中设置 `LOG_SQL_DSN`。两个地址都须以 `postgres://` 或 `postgresql://` 开头，详见[数据库配置](./environment-variables.md#数据库)。

### 站点入口和健康检查

服务地址填公开域名，例如 `https://example.com`。网关根据登记的站点生成外部链接。下表使用默认个人站路径 `retail`。如首次迁移前已指定其他 `RETAIL_SITE_PATH`，个人站示例统一换成该路径。

| 用途 | 地址 |
| --- | --- |
| 安装和平台管理 | `https://example.com/platform/` |
| 健康检查 | `GET https://example.com/platform/api/status` |
| 个人控制台和登录 | `https://example.com/retail/`、`POST /retail/api/user/login` |
| 个人 OpenAI Base URL | `https://example.com/retail/v1` |
| 企业控制台和 OpenAI Base URL | 例如 `https://example.com/企业1/`、`https://example.com/%E4%BC%81%E4%B8%9A1/v1` |

`platform`、`retail` 及已登记的路径始终保留。平台管理员开户后复制企业专属地址，无需按企业修改代理规则。客户端会自行追加 `/v1` 时，填相应站点根地址。平台和企业管理员应在各自站点完成多因素验证配置，再操作开户、充值和权限变更。

[Compose 探针](../../docker-compose.yml)与外部监控均应检查平台健康接口，预期 HTTP 200 和 `{"success":true}`。该响应只表明网关可访问且平台站点可解析。还需单独核对安装状态、版本和业务请求。

### 远程 Rust 网关

**首次配置** 在「Rust 网关管理 → 添加服务器」打开向导。已有可用别名时可直接登记，或点击「配置新的 SSH 主机」。向导适用于标准 Docker Compose 服务和容器名 `new-api`。请使用事先核实主机身份的管理员 SSH 别名，目标机需支持免密 sudo、systemd、OpenSSL 和 Ed25519 主机密钥。先确认私网 IPv4 可达、远端 CPR 正在回环端口提供 HTTP、同一私网 IP 的 443 端口使用受系统信任的 CPR 域名证书。防火墙只允许受信任的来源访问。

1. 在 New API 宿主机以拥有该别名的账号执行第一段命令。命令只用于尚无 `cpr-deploy` 和 `/etc/cpr-transfer` 的主机。专用 SSH 私钥和客户端私钥留在宿主机，服务端私钥在远端生成。临时签发 CA 私钥在命令结束时清理，叶证书有效期一年，到期前需更换整套信任材料。命令开启网关侧 Chat 和私有 WS 能力，关闭快照。若中途失败，先核对已创建的账号、目录和文件，避免覆盖已有配置。
2. 首次挂载时在 Compose 项目目录执行第二段命令。先备份配置并安排维护窗口。命令创建 `compose.override.yaml`，挂载两个只读目录并设置 `CPR_TRANSFER_PROFILES_FILE=/etc/new-api/cpr/profiles.json`。若容器 UID 缺少账号，额外挂载补齐该 UID 的容器 passwd 副本。自定义 Compose 覆盖文件或已有传输清单时，请先合并配置。使用显式 `-f` 时需同时指定覆盖文件。新增其他服务器无需重复挂载。
3. 点击「检查配置」检查本地账号和文件是否可读，再保存并验证身份。登记后自动探测 SSH。确认部署后，在类型 65 渠道中使用向导显示的配置名与基础地址，另行验证通道健康。关闭向导不会撤销已在终端执行的操作。

**手工配置和日常维护**

超级管理员在「Rust 网关管理」查看和维护已登记的 CPR 私有传输服务。首次使用需要带有 OpenSSH 客户端的本版 Docker 镜像。只在线替换旧镜像内的应用无法安装系统依赖，请先换用本版镜像并保留数据卷。后续应用在线升级或回退会同时更换内嵌网关包，远端服务由管理员逐台确认同步。

1. 在 Linux x86_64 远端准备专用非 root 账号、可写且允许执行文件的主目录、Bash、GNU coreutils、grep、flock 和支持用户服务的 systemd。该账号应已开通免密 SSH 公钥登录，启用 linger，并能使用 `systemctl --user` 和 `systemd-run --user --wait --collect`。建议专用账号只承载这一个服务，限制登录来源、禁止密钥转发和端口转发，无需 sudo。
2. 将[网关配置](../../cpr-transfer/README.md#独立运行)预置到远端 `/etc/cpr-transfer/transfer.json`，使用证书和密钥的绝对路径。由运维保管文件并为服务账号授予只读权限。检查端口、私网防火墙、CPR 回环地址、客户端证书固定值和服务端域名。已有手动安装的系统级服务应先安排切换，避免占用同一端口。控制台不接管其他服务。
3. 在 New API 宿主机准备专用目录 `/etc/new-api/cpr-ssh/`，放入免密专用私钥、事先通过可信渠道核对过指纹的 `known_hosts` 和 `config`。按实际 HostName 登记主机公钥，非默认端口使用 `[主机名]:端口`。目录和私钥仅允许容器内运行账号读取，私钥权限设为 0600。不要挂载整份个人 SSH 配置、个人密钥目录或 SSH agent。配置示例如下。

   ```sshconfig
   Host gateway-west
       HostName transfer.internal.example
       User cpr-deploy
       Port 22
       IdentityFile /etc/new-api/cpr-ssh/west_ed25519
   ```

   每台主机对应一个唯一 Host。别名由 1 至 64 个字母、数字、点、下划线或连字符组成，以字母或数字开头。每节只允许上述四个配置项，Port 可省略，私钥文件必须直接放在该目录下。配置文件上限 64 KiB。遇到重复、通配符、外部引用、代理命令等无效配置时，整个别名清单不可用。
4. 在 Compose 的 `services.new-api.volumes` 添加 `/etc/new-api/cpr-ssh:/etc/new-api/cpr-ssh:ro` 并重建容器。通过浏览器以超级管理员身份登录，添加已配置的服务器别名，检查 SSH 探测结果并选择「部署」。所有变更均要求独立的二次验证。更新时核对目标版本与 SHA-256，选择「同步更新」。每次只运行一个安装任务。更换别名或移除记录只影响本地清单，远端服务继续运行。

首次部署创建用户单元 `new-api-cpr.service`，二进制位于 `~/.local/lib/new-api-cpr/cpr-transfer`。程序只发送本次应用发布包中的 Linux amd64 网关，校验上传文件和就绪进程的摘要，保留远端配置与 mTLS。更新会重启服务，建议先排空流量，长连接可能中断，快照随进程重置。健康检查失败会尝试恢复旧程序和单元。SSH 超时或服务端重启时请先重新探测，远端安装单元可能仍在完成切换。若回退失败，运维应在该账号下检查 `systemctl --user status new-api-cpr.service` 和 `journalctl --user -u new-api-cpr.service`，核对证书、端口和配置，再同步已确认的版本。

**传输配置** 选择已部署的服务器（例如 `gateway-west`），确保 SSH 别名与 `CPR_TRANSFER_PROFILES_FILE` 中的配置名相同。老版本先点「同步更新」。页面通过 mTLS 查询能力，核对 SSH 进程代次后开放设置。「单次原文上限」可设为 1–64 MiB 的整数，默认 24 MiB，建议 32 MiB。调高前请按[传输资源说明](../guides/channel-settings.md#传输资源与版本兼容)核对网关可用内存。缓存容量可设为 1–128 MiB，有效期 1–60 秒。允许短时缓存后仍需在相应渠道中明确启用缓存。关闭缓存后容量和时长保留，下次开启时沿用。

「保存并同步」需要二次验证。New API 在本地 `/data/cpr-policies/` 暂存设置，经 SSH 将传输设置写入远端工作目录的 `transport.json`，重启用户服务并回读新进程的能力。核对成功后原子替换本地配置，读写不涉及只读清单和证书。请在维护窗口操作。重启失败时尝试恢复旧配置。若连接中断或两端设置不同，页面提示重新同步，私有请求会停用快照。替换证书、地址或清单配置后需要重新核对授权。「清空缓存」清除网关快照和相应渠道的本地索引，计数器保留，运行中的请求仍可能生成新快照。

**节省流量百分比** 与「实际节省流量」一同展示，计算公式为 `(累计原文字节 − 累计传输字节) ÷ 累计原文字节 × 100%`。统计当前网关进程处理的私有 HTTP 和 WebSocket 请求。传输量包含 CPR 帧头和未命中缓存的差量帧，补发时原文只计算一次。若传输量超过原文，百分比为负并标注「膨胀」，实际节省字节显示为零。旧网关或尚无原文数据时显示「—」，更新网关后从新进程开始累计。

页面按每页 5 条展示最近 80 条安装与运行事件及当前进程的聚合统计。指标与网关 `/metrics` 共用数据源，每两秒写入用户私有运行目录，按进程 ID 核对。累计计数从进程启动时计算。详情不返回原始日志、SSH 命令输出、密钥、请求或响应内容。部署不会自动修改[类型 65 渠道和传输配置](../guides/channel-settings.md#独立-cpr-渠道)。

### 从旧版迁移

**升级前确认主库和独立日志库均已使用 PostgreSQL。** 使用其他数据库的旧实例需要先停写、备份并导出数据，在隔离环境迁入 PostgreSQL，校验记录数量、主键序列、用户余额、渠道配置和历史日志。网关会在当前连接的数据库内升级表结构、登记站点并补齐旧记录的归属，其他数据库产品的数据仍需自行导入 PostgreSQL。切换连接后若意外看到初始化向导，请停服核对连接目标，避免在空库重新初始化。保留旧库和备份，直到确认迁移成功。

首次引入站点前缀按以下顺序切换，在线安装同样需要这些准备。

1. 在隔离的备份副本上演练升级和重复启动。记录旧版本、主库和日志库版本、迁移耗时及余额。确认 `RETAIL_SITE_PATH` 初值，默认使用 `retail`。首次登记后保持不变。已有同名自定义入口须先处理冲突。
2. 清点 SDK、桌面端、脚本、深层书签、反向代理和监控的地址。准备个人站 `/retail/` 和平台 `/platform/` 的新配置。更新供应商登记的完整回调，例如 GitHub 登录 `https://example.com/retail/oauth/github`、Stripe 通知 `https://example.com/retail/api/stripe/webhook`、易支付通知 `https://example.com/retail/api/user/epay/notify`。关闭旧入口前停止发起新付款和授权，处理完依赖旧通知地址的订单及进行中的授权。供应商无法配置新地址时先关闭对应功能。
3. 暂停新请求，等待在途请求结束，核对异步任务、退款、未结订单和最后一批记账。暂时保留管理通道。准备切换反向代理与健康探针，移除无前缀的业务转发和通用 HTML 回退。旧控制台会话及未完成的登录挑战将在迁移时失效，提前通知用户重新登录。

**更换镜像时**，在 Compose 的 `new-api` 服务中设置 `stop_grace_period: 180s`。如调大了 `SHUTDOWN_TIMEOUT_SECONDS`，请在该值之外为任务结束、退款、记账和看板统计额外预留至少 55 秒。

1. 停掉旧服务，保留主库、独立日志库、数据目录、更新目录、配置和密钥的一致性备份。保留原来的 `SESSION_SECRET`、`CRYPTO_SECRET` 和已验证的 PostgreSQL 连接配置。既有 PostgreSQL 卷使用初始化时的密码，修改环境变量不会重置它。
2. 使用带签名的发布镜像，保留原来的数据挂载和 Compose 项目名，确认 `./updates:/updates` 可写且允许执行文件。将 Compose 与外部探针改为 `GET /platform/api/status`。
3. 移除旧的节点与版本覆盖设置，保留镜像入口，执行 `docker compose up -d`。网关启动时自动迁移。历史实例记录和旧列保留在数据库中。

**开放流量前**，检查 `/platform/api/status`，确认无前缀的 `/api/user/login` 和 `/v1/models` 返回 404。平台管理员从 `/platform/` 登录，个人用户从 `/retail/` 重新登录。清理旧域名根路径下的会话 Cookie 和过期的前端缓存。核对原个人 Key 在 `/retail/v1/models` 的模型列表和扣费，复核余额、VIP、订阅、开票、异步任务、支付通知和日志。迁移不创建企业、不转移个人资产。个人业务验证通过后，再用测试企业核对激活、组授权、计价、充值、调用和退款对账。

已有企业的部署须先完成[企业用户库配置](#企业用户库)并备份。网关按成员关系核对归属，复制企业资料和密码哈希，沿用原用户 ID。若归属冲突、企业账号带有个人余额或旧访问令牌，先停服核对相关记录。用户 ID 沿用主库的 `users.id` 序列，迁移账号需要调整该序列的权限。

切换成功后，主库 `users` 仅保留个人及平台账号。原有 Key、任务、账目和会话继续引用原 ID。开放流量前在平台「企业管理 → 用户列表」按企业核对管理员和员工，验证企业登录、价格与余额，并确认个人列表不含企业账号。切换成功后禁止直接降级。

### 在线升级

获授权的管理员在平台「系统维护」页面（`/platform/system-settings/operations/update-checker`）打开更新弹窗，可查看当前版本、最新正式版、构建、部署方式和发布说明。服务端从本仓库最近 100 条公开发布记录中选择与运行版本同一主版本、发布文件完整的最新正式版，缓存一分钟。即使当前运行预发布版，在线更新也只提供更高的正式版。旧版已下载但尚未重启的预发布包不再作为更新目标。

平台从管理员接口 `/platform/api/system-update/status` 读取当前运行版本。若显示「未知版本」，点击「检查更新」重试，同时确认反向代理允许已登录的管理员访问该接口。健康探针 `/platform/api/status` 只返回服务状态。受此问题影响的 v0.6.x 和 v0.7.0 如无法显示下载按钮，请先备份数据库和数据卷，再按发布说明更换签名镜像并刷新页面。

正式版默认支持在线安装。v0.4.0 起的官方单实例 Docker 部署可跨过中间版本，直接安装符合条件的新版。更早的镜像如缺少 OpenSSH 或仍使用其他数据库，请先按上文迁移。

弹窗根据签名清单显示最低安装版本。升级成功后不能手动回退时，页面会提示先备份，仍可下载并重启。旧控制台可能只显示发布说明，请一并阅读。

超级管理员点击“下载更新”并完成二次验证。服务端重新核对目标，验证 Ed25519 签名、平台、最低版本和 SHA-256，下载期间原服务继续运行。弹窗显示下载进度和各阶段的时间，关闭后可重新打开查看。备份数据库后点击“重启服务”，确认目标并再次验证。服务等待请求结束，重启期间短暂不可用。新版本完成迁移、数据库连通检查和端口绑定后，页面确认操作编号与运行版本并自动刷新。

**从无前缀版本在线切换时**，先完成[旧版迁移准备](#从旧版迁移)和备份，确认迁移能在三分钟内完成。旧页面的状态轮询地址和会话在切换后会失效。请从 `/platform/` 重新登录核对版本、操作编号及运行状态，避免重复发起更新。在线更新只更换应用，原 Compose 配置和容器探针不会自动修改。先切换外部监控，在维护窗口更新 Compose 并保留原数据卷和更新目录重建网关，确认新探针生效。大库迁移若超出启动超时，改用维护窗口更换签名镜像。

启动进程在镜像中，应用及内嵌前端以 `new-api-<tag>` 发布，附 `checksums-linux.txt`。更新写入 `/updates`，容器重建后重新校验并加载。无需挂载 Docker 套接字。镜像版本高于卷内运行版本时优先使用镜像。

### 恢复

新进程在确认就绪前退出或三分钟内未就绪，启动进程会尝试恢复旧应用。升级成功后，只有当前版本的签名清单明确支持手动回退时，才能从弹窗切回上一个版本。手动回退前，服务端会验证更新目录中的旧程序，或核对镜像内置程序的版本。禁止回退或找不到可用的旧程序时，服务端会返回错误，保持当前应用运行并保留已下载的更新。两种恢复方式都不会还原数据库。

首次站点迁移后即使启动失败而旧应用重新接管，原会话和验证流程也可能已失效。先核对实际运行版本，恢复相应代理和探针路径，再重新登录。更换镜像与在线候选进程试启的恢复方式不同，手工更换镜像需要自行保留和恢复原环境。

**企业开户或产生企业账务后，禁止把旧版直接连到当前数据库。** 旧版无法核验站点归属，也无法按原预留和合同快照结算。单个企业异常时，平台可暂停该企业的新调用，保留在途处理、退款和管理员只读对账。需要恢复备份时先停写、核对备份之后的支付及账务流水，制定差额处理方案，避免丢失已发生的扣款或重复入账。

遇到启动失败，先查看 `docker compose logs new-api`。如需从备份恢复，请停服并保留更新目录副本，再使用对应镜像和匹配的数据库、数据卷与配置备份。需要更新基础镜像时，请按发布说明更新 Compose 镜像摘要。

涉及早期版本时，先核对[更新日志](../../CHANGELOG.md)中的升级和回退限制。例如，v0.2.2 回退至 v0.2.0 需检查未结订单的到账额度，直接换镜像会跳过检查。请核实支付平台结果，等待回调或仅对已确认付款的订单补单。不要将未付款订单标为成功。回退后，原有订单全部处理完毕前不要修改换算倍率。

## 维护者发布

版本记录在 [release/version.json](../../release/version.json)。首次发版在受控环境生成一次 Ed25519 私钥（`openssl genpkey -algorithm ED25519`），将 PEM 保存为 GitHub Actions 的 `RELEASE_SIGNING_KEY`，安全备份并长期复用。私钥不进入仓库或容器。确保 GHCR 软件包与 GitHub Releases 均公开可读。

在最新的 main 上先执行 `scripts/publish --check <tag>`，确认后执行 `scripts/publish <tag>`。脚本归档更新日志，创建提交和标签并原子推送。检查与正式发布应使用相同参数。

- 1.0.0 系列的在线安装最低版本为 v1.0.0。只有运行环境或迁移有实际前置要求时才用 `--minimum-version` 指定其他起点。
- 旧 Docker 启动进程在每次启动应用时都要求第 1 版签名清单含 `rollback_safe: true`。新发布包保留该字段，保证未就绪时能恢复旧进程。就绪前的迁移和写入需兼容旧应用，破坏性变更应分阶段实施。
- 新签名字段 `manual_rollback_safe` 默认关闭。仅当最低版本至上一版本的应用能读取新版运行后写入的数据与配置时，才用 `--rollback-safe` 开放手动回退。旧清单缺少此字段时沿用原有回退声明。手动回退权限不影响在线安装。首次引入站点隔离的版本保持 `manual_rollback_safe: false`，发布命令省略 `--rollback-safe`。仅通过新版本迁移测试不足以确认旧程序能安全接管企业数据。

如需先部署再公开正式版，在检查与发布命令中都加入 `--stage`。工作流完成签名后创建草稿，版本镜像可按摘要拉取。校验草稿签名和镜像，完成目标服务器部署与健康检查后，用 `gh api -X PATCH repos/Victor-Tau/new-api/releases/草稿编号 -f tag_name=版本标签 -f name="verified sha256:完整镜像摘要" -F draft=true` 确认，务必显式传递原标签。同一工作流会恢复版本标题、公开 Release 并推进 latest。等待超过一小时或校验失败时保留草稿，请勿确认未通过验收的版本。若工作流已停止，先核对并确认原草稿，再从 main 手动触发 release.yml，填写原 tag 和 resume_digest，复核签名并继续发布原资产。

默认情况下，[发布工作流](../../.github/workflows/release.yml)并行构建前端和 Rust 网关、验证更新策略及 TokenKit。组装任务只接收本次运行中与标签提交一致的组件，下载时校验摘要。工作流只链接一次应用，使用同一个二进制制作 Linux amd64 镜像和在线更新包。校验版本、校验和及签名后，工作流自动创建 GitHub Release，上传安装包和固定镜像摘要的 Compose 配置。只有正式版推进 latest。更换签名密钥后需要先手动更换镜像。
