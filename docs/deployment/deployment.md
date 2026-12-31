# 部署指南

1.5.0 使用[四服务 Docker 安装](#四服务-docker-安装)。运行参数见[环境变量](./environment-variables.md)。服务端发布目标为 Linux amd64。

## 四服务 Docker 安装

新安装只使用空库。已有 v1.0.0、v1.1.0 或 v1.1.1 实例请按[升级步骤](#在线升级)保留数据。从 0.x 切换时，保留原版数据与配置的独立备份，禁止把 0.x 数据卷、连接或整份环境文件交给新进程。安装需要 Linux amd64、Docker Compose v2（支持 `up --wait`）、Bash 和支持 Ed25519 的 OpenSSL。准备三个独立 HTTPS 域名和仓库外尚不存在的安装目录。安装目录包含私钥，须放在网站根目录之外。每个服务只运行一个实例。

### 使用发布包

从[本仓库 Releases](https://github.com/Victor-Tau/new-api/releases)下载同一版本的 `install.sh` 和 `new-api-customer-v1.5.0.tar.gz`，核对资产摘要。仓库中的 [install.sh](../../deploy/install.sh) 是发布模板，正式安装器由工作流写入版本、校验值和初始化脚本。安装器还需要 `curl`、`sha256sum` 和 `base64`。

```sh
sh install.sh /srv/new-api-1 https://admin.example.com https://user.example.com https://biz.example.com
```

安装器校验该版本的 Compose 清单，按摘要拉取镜像。若拉取失败，它会下载同版 Docker 镜像包，核对 SHA-256 后导入。数据库镜像 `postgres:16-alpine` 仍需单独拉取或提前导入。解压客户静态包，把 `customer-dist/` 部署到个人和企业前端，按包内 `customer-site.conf.example` 分别配置代理。

### Docker

需要手动预载镜像时，从同一 Release 下载 Docker 镜像包和同名 `.sha256` 文件，在下载目录执行以下命令。再将导入的镜像名 `ghcr.io/victor-tau/new-api:v1.5.0` 作为[仓库脚本](#使用仓库脚本)的镜像参数。数据库镜像也须提前准备。

```sh
tag=v1.5.0
archive="new-api-docker-$tag-linux-amd64.tar.gz"
sha256sum -c "$archive.sha256" && docker load -i "$archive"
```

### 使用仓库脚本

准备已核实的 1.5.0 镜像，在仓库根目录运行[安装脚本](../../scripts/domain-stack)。下例使用本地镜像名 `new-api:1.5.0`，也可以传入完整镜像摘要。两种安装方式最后三个参数依次为平台、个人、企业的独立 HTTPS 来源，用小写域名，不含路径或尾斜杠。

```bash
scripts/domain-stack init /srv/new-api-1 new-api:1.5.0 \
  https://admin.example.com https://user.example.com https://biz.example.com
```

需要预先调整端口或个人路径时，将 `init` 换成 `prepare`，修改新目录下 `.env` 的 `PLATFORM_PORT`、`RETAIL_PORT`、`ENTERPRISE_PORT` 或 `RETAIL_SITE_PATH`，再从仓库根目录执行 `scripts/domain-stack bootstrap /srv/new-api-1`。保留随机生成的项目名，避免误用其他安装的数据卷。安装程序先核对镜像版本，再启动四个独立的 PostgreSQL 实例，依次执行 `new-api domain-init platform`、`retail` 和 `enterprise` 的初始化命令，并为每个数据库创建受限运行账号。初始化只执行一次。若中途失败，先检查日志和卷状态，保留已有数据和标识，重新准备空库。

### 站点入口和健康检查

两种安装方式完成后，在宿主机上检查容器及入口。示例使用默认路径和端口。

```sh
cd /srv/new-api-1
docker compose ps
curl -fsS http://127.0.0.1:3000/platform/api/status
curl -fsS http://127.0.0.1:3001/retail/api/site/bootstrap
```

[Compose 清单](../../docker-compose.yml)将三个公开服务的端口映射到宿主机回环。数据库及模型服务不发布端口。平台接口返回 200 只表示平台可访问。个人和企业前端需分别核对页面与本站接口。

| 来源 | 默认代理目标 | 公开入口 |
| --- | --- | --- |
| 平台 | `127.0.0.1:3000` | `https://admin.example.com/platform/`，先限制访问来源，创建超级管理员并完成二次验证 |
| 个人 | `127.0.0.1:3001` | `https://user.example.com/retail/`，模型 Base URL 为 `https://user.example.com/retail/v1` |
| 企业 | `127.0.0.1:3002` | 使用平台开户返回的企业路径，例如 `https://biz.example.com/acme/`，核对 `/acme/api/site/bootstrap` |

客户站由外部前端提供页面，按[代理说明](#反向代理)连接后台。首次开放注册和模型调用前完成[配置发布](./environment-variables.md#本地构建和接入)，检查三个订阅方的回执。

- 每个服务只读取本域的部署参数、专属证书和状态目录。超级管理员在「系统设置 → 运维 → 系统维护 → [服务配置](./environment-variables.md#后台配置入口)」选择目标服务，保存后重启并核对状态。需要传递客户端 IP 时，按站点修改 `TRUSTED_PROXIES`。标准安装默认不信任代理。
- 「模型服务 → 渠道配置」保存渠道后，在编辑页[配置并验证上游凭据](../guides/channel-settings.md)。在「模型权限组」关联渠道并发布，确认三个接收方回执。凭据更换、撤销、紧急禁用和恢复即时生效，不必重建容器。
- 服务证书有效期为 365 天，使用独立 CA、Ed25519、对应服务 DNS 名和 `spiffe://new-api/<服务>` 身份。到期前安排轮换，签发私钥 `private/admin/ca.key` 离线保管。限制整个安装目录、Docker 管理权限和备份的访问，避免输出含凭据的完整 Compose 配置。
- 常规启动在安装目录执行 `docker compose up -d`。停写后对四个数据库卷做一致备份，同时保存 `compose.yaml`、`.env`、`private/` 和 `state/`。企业两库保持同一恢复点，模型服务的 `state/relay/` 包含未确认回执。恢复前核对配对和资金记录，禁止删除归属标识、复用其他站点的数据或执行 `docker compose down -v`。

## 业务域分库

手动部署也需要四个独立的 PostgreSQL 空库。每个连接只选中一个 schema。初始化会检查全库的用户表、序列、类型和函数，在旧库新建 schema 仍会被拒绝。平台、个人和企业进程分别使用自己的 `SQL_DSN`，企业进程另持有企业资料库的 `ORG_SQL_DSN`。可选的 `LOG_SQL_DSN` 也需每个域独享。主库、资料库和独立日志库应使用不同库名。初始化时确定日志是否独立和 `RETAIL_SITE_PATH`，后续启动须保持一致。使用各自的建表账号和独立环境依次运行 `new-api domain-init platform`、`new-api domain-init retail` 和 `new-api domain-init enterprise`。随后改用受限账号，分别运行 `new-api platform`、`new-api retail`、`new-api enterprise` 和 `new-api relay`。权限、证书和启动检查可参考[安装脚本](../../scripts/domain-stack)。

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
| 10 中断与任务 | [断流与重放](../../router/shared_relay_test.go) | 不确定用量保留待核对。Midjourney 与实时协议分别验证超时、跨月、重复与乱序事件 |
| 11 单站故障 | [进程重启与补投](../../internal/siteapp/process_test.go) | 分别断开个人库、企业资料库和模型服务，核对另一站可用性、账单查询与未决记录 |
| 12 成对恢复 | [分库重启](../../model/domain_database_test.go)、[结算补收](../../router/shared_relay_test.go) | 同批恢复企业两库，连续重启两次并重放未确认事件。核对资料、余额、预留、流水、订单和任务，记录恢复点及耗时 |

## 反向代理

- 平台域名将 `/platform/` 下的页面和 API 一并转发到平台服务。个人与企业域名各自部署客户静态包，参照[客户站 Nginx 示例](../../deploy/customer-site.conf.example)将本站 API、模型和任务接口转发给对应服务。前端在其他主机时，通过受保护的代理或隧道连接后台的回环端口。
- Nginx 的 `proxy_pass` 不带 URI 部分，保留原始路径、编码、查询串、Host 和 Origin。不要剥离站点前缀、二次解码、合并路径段或把未知接口改写为首页。
- 平台控制台静态资源保留 `/platform/` 前缀。客户包从本站根路径加载 `/static/`，仅页面路由回退至 `index.html`。不要跨站点缓存首页或授权响应，禁止把 Cookie Path 统一改写为 `/`。
- 在代理外侧验证中文企业路径、等价的 UTF-8 百分号编码、深层刷新和下载。非法路径应被拒绝，未知站点和未开放 API 返回 404。独立 CPR 源服务使用自己的协议路径，勿把控制台前缀转发给上游。
- 关闭响应缓冲，否则流式输出会延迟。
- 转发 WebSocket 升级请求，Realtime 和 Responses WebSocket 依赖它。
- 读取超时应大于 `STREAMING_TIMEOUT`（默认 300 秒）。
- 设置 `TRUSTED_PROXIES` 为代理自身的地址，规则见[可信代理与 IP 限流](../architecture/authentication.md#可信代理与-ip-限流)。

## 远程 Rust 网关

以下步骤供使用类型 65 渠道的部署选用。平台负责 SSH 管理，模型服务负责请求转发。旧版向导生成的宿主机命令依赖名为 `new-api` 的单容器，不能直接用于四服务部署。正式版镜像包含 OpenSSH 客户端，开发镜像可能缺少所需组件。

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
4. 仅在 Compose 的 `services.platform.volumes` 添加 `/etc/new-api/cpr-ssh:/etc/new-api/cpr-ssh:ro`。给平台和 `relay` 分别只读挂载各自的 CPR 清单和证书，配置 `CPR_TRANSFER_PROFILES_FILE` 后重建对应容器。通过浏览器以超级管理员身份登录，添加已配置的服务器别名，检查 SSH 探测结果并选择「部署」。所有变更均要求独立的二次验证。更新时核对目标版本与 SHA-256，选择「同步更新」。每次只运行一个安装任务。更换别名或移除记录只影响本地清单，远端服务继续运行。

首次部署创建用户单元 `new-api-cpr.service`，二进制位于 `~/.local/lib/new-api-cpr/cpr-transfer`。程序只发送本次应用发布包中的 Linux amd64 网关，校验上传文件和就绪进程的摘要，保留远端配置与 mTLS。更新会重启服务，建议先排空流量，长连接可能中断，快照随进程重置。健康检查失败会尝试恢复旧程序和单元。SSH 超时或服务端重启时请先重新探测，远端安装单元可能仍在完成切换。若回退失败，运维应在该账号下检查 `systemctl --user status new-api-cpr.service` 和 `journalctl --user -u new-api-cpr.service`，核对证书、端口和配置，再同步已确认的版本。

**传输配置** 选择已部署的服务器（例如 `gateway-west`），确保 SSH 别名与 `CPR_TRANSFER_PROFILES_FILE` 中的配置名相同。老版本先点「同步更新」。页面通过 mTLS 查询能力，核对 SSH 进程代次后开放设置。「单次原文上限」可设为 1–64 MiB 的整数，默认 24 MiB，建议 32 MiB。调高前请按[传输资源说明](../guides/channel-settings.md#传输资源与版本兼容)核对网关可用内存。缓存容量可设为 1–128 MiB，有效期 1–60 秒。允许短时缓存后仍需在相应渠道中明确启用缓存。关闭缓存后容量和时长保留，下次开启时沿用。

「保存并同步」需要二次验证。New API 在本地 `/data/cpr-policies/` 暂存设置，经 SSH 将传输设置写入远端工作目录的 `transport.json`，重启用户服务并回读新进程的能力。核对成功后原子替换本地配置，读写不涉及只读清单和证书。请在维护窗口操作。重启失败时尝试恢复旧配置。若连接中断或两端设置不同，页面提示重新同步，私有请求会停用快照。替换证书、地址或清单配置后需要重新核对授权。「清空缓存」清除网关快照和相应渠道的本地索引，计数器保留，运行中的请求仍可能生成新快照。

**节省流量百分比** 与「实际节省流量」一同展示，计算公式为 `(累计原文字节 − 累计传输字节) ÷ 累计原文字节 × 100%`。统计当前网关进程处理的私有 HTTP 和 WebSocket 请求。传输量包含 CPR 帧头和未命中缓存的差量帧，补发时原文只计算一次。若传输量超过原文，百分比为负并标注「膨胀」，实际节省字节显示为零。旧网关或尚无原文数据时显示「—」，更新网关后从新进程开始累计。

页面按每页 5 条展示最近 80 条安装与运行事件及当前进程的聚合统计。指标与网关 `/metrics` 共用数据源，每两秒写入用户私有运行目录，按进程 ID 核对。累计计数从进程启动时计算。详情不返回原始日志、SSH 命令输出、密钥、请求或响应内容。部署不会自动修改[类型 65 渠道和传输配置](../guides/channel-settings.md#独立-cpr-渠道)。

## 从旧版迁移

**0.x 不能原地升级到 1.0.0。** 旧环境的安装、迁移和回退方法见[运维存档](#08-及以前版本的运维存档)。

在独立目录按[全新安装](#四服务-docker-安装)准备新环境。新库不导入旧账号、密钥、余额、订单、任务和会话。切换前停止旧站新增业务，在原环境核对在途请求、异步任务、支付和退款，保存一致备份。旧订单的通知仍需由原系统处理。

- 更新 SDK、脚本、书签及监控中的站点地址和凭据。客户端自动追加 `/v1` 时填站点根地址，如 `https://user.example.com/retail`。
- 逐项核对供应商登记的回调，如 GitHub 登录 `https://user.example.com/retail/oauth/github`、Stripe 通知 `https://user.example.com/retail/api/stripe/webhook`、易支付充值通知 `https://user.example.com/retail/api/user/epay/notify`。旧回调未处理完或供应商暂不支持新地址时，先暂停对应业务。
- 开放流量前确认无前缀的 `/api/user/login` 和 `/v1/models` 返回 404。清理旧站缓存，分别用个人和企业的新凭据验证调用、扣费、退款和日志。

### 核对客户入口 IP

[客户代理示例](../../deploy/customer-site.conf.example)的 `log_format` 放在 nginx 的 `http` 配置块内，只声明一次。为两站分别启用 `access_log`，确认日志目录权限并配置轮转。用响应的 `X-Entry-Request-Id` 在代理日志中查找来源 IP、状态和字节数。对外 API 的站点访问日志另按站点请求编号查询。入口记录独立于计费设置。

直连服务保留 `TRUSTED_PROXIES=none`。经代理时，在站点只填直连代理的地址，让该代理用 `$remote_addr` 覆盖转发头。若 nginx 前还有负载均衡器，先用 `set_real_ip_from` 限定该上游的实际地址，配置其传递的 `real_ip_header`，再传给站点。勿信任任意客户端提交的 IP。

## 在线升级

本版两站与共享 Relay 使用二进制执行帧。升级时排空在途请求并暂停派发，四个进程一起停、一起切换版本。保留 `RELAY_STATE_DIR` 及两站的结算记录。新程序可补取并确认普通请求的旧回执，旧插件任务另行人工核对。若调用结果仍不明确，保留原预留并核对上游记录，禁止重发或直接退款。执行 `docker compose exec relay /new-api --relay-engine` 可核对正式版的 Rust 引擎和 jemalloc 版本。

**授权核对**　首次启动前请备份各站数据库及配置。个人站会保存旧用户的默认组、可用组和自动顺序，升级后 VIP、订阅和邮箱资格的变化不会给现有用户增加模型权限。新建个人用户只继承已启用并发布的默认开放组。进入「模型服务 → 模型权限组」，先核对模型资料中的供应商，再选择渠道，按需设置白名单和黑名单。显式零价可用，缺价时无法调用。发布后等三个订阅方都确认，再为个人用户分配组，为企业配置合同和成员授权。同名新组会阻止沿用旧组授权。将旧用户切换为显式授权时，请为原来跟随账号默认组的 Key 重新选组，并核对单组和 Auto 密钥的模型列表。

**从 v1.4.0 升级**　同步升级四服务和两站客户静态包。原有环境、站点配置和渠道凭据继续生效。首次通过后台修改前请确认四个角色均有独立、持久且可写的工作目录，模型服务使用 `RELAY_STATE_DIR`，标准 Compose 已挂载。完整备份各自的 `state/<角色>/`，包括隐藏的 `.admin-<角色>` 目录。加密密钥和数据须成套保管，恢复旧备份后应重新核对密钥轮换和禁用记录。更换凭据前，核对上游地址和渠道类型。

在平台顶栏选择「用户测试 Demo → C 端（个人）」时，新标签页直接进入个人站，使用该站自己的登录状态。操作会写入实际个人账号，测试前请确认账号和余额。请确保浏览器可访问个人站配置的 HTTPS 地址且该地址已部署客户静态包。B 端仍在平台内测试。

**从 v1.3.0 升级**　保留原有授权、渠道关联、定价组、分配和折扣。已有权限组的「默认对 C 端用户开放」初始关闭。只在「模型权限组」里选择或移除渠道，保存后先看权限矩阵，再到发布预览核对受影响人数与模型。个人站应用配置后，开启会让新老账号继承，关闭只收回继承权限。访客展示和企业合同单独配置。

在「C 端管理 → 用户管理」核对旧空授权。无法判断过去是否明确撤权的账号保持关闭，管理员可逐组恢复继承或允许账号接受默认组。明确清空会停止继承。批量修改一次只更改所选项目，最多选择 100 个账号。检查 Key 时还要核对它选中的组和模型限制。

首次应用新权限配置时，企业站将原先继承的非单位组倍率移到合同组。核对锁价、浮动价和单模型例外。个人设置中的 `record_ip_log` 和 `accept_unset_model_ratio_model` 将被清理。旧版客户端提交这两项不再生效。

**个人站价格核对**　首次启动会按每个旧账号默认线路的有效倍率建立零售定价，保留原配置和历史订单。所有密钥共用同一价格，原先单独指定线路的密钥不再享有独立倍率。恢复流量前，从「C 端管理 → 零售价目组」核对 default 和迁入的 legacy- 组。旧倍率已含组合组的优惠，新增动态优惠前先核对基价。

「用户管理」分列显示权限组、定价组和折扣组。打开「授权与定价」或选中多个用户批量更换定价组、增减手动折扣。个人顺序在单用户详情调整，VIP 与大学生资格随账号条件生效。组内编辑仅调整规则。展开「零售价目组」或「消费折扣」卡片后，可切换组继续编辑，折叠不改变顺序。保存时若有其他人改过分配或规则，先记下本次输入，再重新读取最新版本并核对。

每个账号使用一个定价组，未分配的用户使用 default。组内优先采用对外模型的覆盖值，其次是供应商和全局倍率。恢复继承会删除当前层覆盖，填零则按零价计费。横向比较以一千输入 token 或一次调用为例，未计折扣。在用户详情中填写输入量、输出量和服务等级，按渠道核对文本请求的折扣和实扣预览。实际请求使用缓存、工具或多模态能力时另计。

在「消费折扣」中按顺序配置消费优惠，每组依次匹配模型、供应商和全局。VIP0 至 VIP5 跟随当前等级，大学生优惠在「VIP 管理」中绑定已验证邮箱域名。调整某位用户的顺序不授予额外资格。消费详情显示基准金额、各步金额和实扣。没有采购数据时，不能把基准金额当作成本。

「充值优惠」沿用原来的分组倍率和金额档位。默认叠加，关闭时取优惠后的较低应付金额。使用 Creem 的商户需确认 API 密钥可创建指定商品的[单次折扣码](https://docs.creem.io/api-reference/endpoint/create-discount-code)。创建失败会停止该笔优惠订单。历史订单以订单记录的实付金额核对。

### 接入四服务在线更新

平台「系统更新」支持在维护窗口内一次切换四个服务和两站客户前端。停机时间包括排空请求、备份、远程网关同步、服务启动和自检。只有超级管理员的同源登录会话可以操作。下载和安装分别绑定目标版本进行二次验证。系统维护和更新弹窗可以查看实际运行版本。超级管理员打开弹窗可查看每台已登记私有网关的探测结果。探测失败不能当作未部署。

**适用范围**　单机 Linux amd64，用本仓库生成的 Compose 项目、四个 PostgreSQL 容器和受限运行账号。保留默认的服务名、数据库名、入口、只读身份目录和状态挂载。使用本机 Docker、Compose v2、GNU tar、GNU coreutils 和支持目录交换的文件系统。宿主机须能够访问 GitHub、GitHub Releases 和 GHCR。独立日志库、自建数据库、其他主机上的前端、单独挂载的静态根目录等自定义部署请使用[手动步骤](#切换与恢复流量)。

1. 明确两个站点实际使用的静态目录。每个目录只放对应的 `customer-dist/` 内容，根下有 `index.html`。可共用一个目录。使用安装目录以外的绝对路径，路径不要含符号链接，父目录必须允许创建和交换目录。不要将配置、上传文件或其他业务内容放入静态目录。宿主代理直接读取该路径。若代理也在容器内，请挂载父目录，避免固定到旧目录。升级前预留足够空间存放镜像、四库备份和副本、两份站点资源、配置与状态目录。
2. 宿主机使用保管部署文件的运维账号运行协调器。如果部署文件由 root 保管而四服务使用独立 UID，协调器由 root 运行，仅将专用套接字和各角色的维护标记交给对应账号，业务账号无需加入 Docker 组。其他部署使用与 `.env` 的 `NEW_API_UID` 相同的运维账号。各角色 `private/<角色>` 目录需归容器 UID 所有，权限 0700。协调器账号需能管理本机 Docker、读写整个安装目录和两站静态目录。限制安装目录和各站父目录的写权限。禁止把 Docker 套接字、备份或数据库管理凭据交给业务容器。平台通过现有只读的 `private/platform` 目录访问专用套接字 `stack.sock`，无须开放网络端口。
3. 从含 `customer_sha256` 的正式版下载 `new-api-<版本>`、`release.json` 和 `release.sig`。使用事先独立核实的 Ed25519 发布公钥检查清单，再检查程序。可从可信的源码检出取得[发布公钥](../../deploy/release.pub)，与已信任版本的公钥比对后放入 `/etc/new-api/release.pub`。v1.1.1 与 v1.2.0 使用的公钥 DER 文件 SHA-256 均为 `7453115af50435c010a356c302acd2400d31a286e62856f6a8a5da362ac16aae`。以下命令在下载目录运行，使用 OpenSSL 3、jq 和 Bash。首次安装宿主程序需要写入受保护的目录。

```bash
set -euo pipefail
openssl pkeyutl -verify -rawin -pubin -inkey /etc/new-api/release.pub \
  -in release.json -sigfile release.sig
tag=$(jq -er 'select(.format == 1 and .platform == "linux/amd64" and
  (.customer_sha256 | test("^[a-f0-9]{64}$"))) | .version' release.json)
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]
printf '%s  %s\n' "$(jq -er .sha256 release.json)" "new-api-$tag" | sha256sum --check -
sudo install -D -m 0755 "new-api-$tag" /usr/local/libexec/new-api-stack-updater
```

4. **v1.1.1 等旧安装只在首次接入时执行下面这一步。** 旧平台无法通过网页自行接入。v1.2.0 的清单未签客户包，无法作为协同升级目标。v1.2.0 企业站在正式受限账号下还可能因资料表禁止原地修改而无法启动，已受影响的实例请先按[手动步骤](#切换与恢复流量)换到修复版。四个服务均在运行且版本相同才可使用以下命令。先阅读[从 v1.1.1 升级](#从-v111-升级)，在外层入口暂停业务流量，保留管理入口。使用当前同一主版本内最新正式版。目标必须允许从现有版本升级。程序会重新核对签名、拉取镜像、备份、切换并退出。不要重新执行 `install.sh` 或 `domain-init`。

```bash
/usr/local/libexec/new-api-stack-updater --stack-updater --bootstrap "$tag" \
  /srv/new-api-1 /srv/retail/customer-dist /srv/enterprise/customer-dist
```

5. 已使用支持协同更新版本的安装从此处启动常驻协调器。按[systemd 示例](../../deploy/new-api-stack-updater.service.example)填写账号及实际路径，共用一个静态目录时只传一次。将文件安装为 `/etc/systemd/system/new-api-stack-updater.service`，执行 `sudo systemctl daemon-reload` 和 `sudo systemctl enable --now new-api-stack-updater.service`。确认平台的 `GET /platform/api/system-update/status` 返回 `coordinated=true`、`managed=true`、`enabled=true`。协调器本身由宿主机维护，轮换验签公钥或变更协调协议时需重新核验并安装它。未接入时按下方手动步骤升级。仅打开单容器 supervisor 无法同步其他角色，平台拒绝这种单独切换。
6. 后续在「系统更新」核对版本及发布说明，下载并确认安装。在切换前确认任务已排空且没有网关部署。切换时平台会短暂断开，保持弹窗打开可自动重查进度。接入前的已登记网关需满足[远程网关要求](#远程-rust-网关)，同名 SSH 别名和 mTLS 配置应指向同一进程，支持 `/transfer/v1/capabilities` 和进程代次，远端有 GNU `sync`。只有确认未部署才跳过。对未登记的独立服务没有管理权限。升级后再次核对探测版本、刷新静态缓存，按发布说明核对配置回执和业务请求。跨越 v1.2.0 时务必先发布更高版本的配置，确认三个订阅方都已接收后再恢复外部流量。

**失败和恢复**　宿主机在安装目录 `.stack-updates/state.json` 持久保存阶段、目标、事件和任务号。对应任务目录含原 `.env`、`compose.yaml`、`private.tar`、`state/`、按传参顺序保存的 `site0/` 和可选 `site1/`、四份 `.dump` 和摘要、网关恢复记录及验签材料。任务结束后在该目录保留 `result.json`，便于下次更新后核对历史。网关在自身账号的 `~/.local/lib/new-api-cpr/.stack-*` 保留最近一次原程序、版本和单元。备份含敏感配置，请限制访问并另做加密异地备份。保留原镜像。正在更新时不要编辑配置、重建服务、操作网关或清理任务目录。

备份失败会尝试直接启动旧容器。切换失败时恢复受影响的网关、静态资源和配置。候选进程已启动时，还会从备份恢复运行状态和数据库。数据库先在同一实例的独立库恢复，再切换库名，失败现场保留为 `failed_<小写任务号>`。确认整体验收和备份保留策略后再由运维清理旧任务和失败库。所有候选进程就绪前保持维护状态。协调器意外退出时重启同一服务，按持久记录恢复。确认开放流量后只完成剩余的开放步骤，禁止自动覆盖新写入或在页面手动降级。

遇到 `recovery_failed` 或平台始终未恢复时，保持入口停流，核对 `journalctl -u new-api-stack-updater.service`、任务记录、容器状态、可用空间和远端用户服务。排除故障后重启协调器以续做恢复。不得自行删除 `stack-hold`、替换任务记录或重新初始化数据库。确需人工处理时先停止协调器并按[恢复步骤](#恢复)核对同一恢复点。

### 从 v1.1.1 升级

**这次升级会停用全部插件。** 在维护窗口开始前先停止新提交，尽量让旧版完成在途任务。在旧控制台按站点导出渠道和模型、用户与密钥的授权组、企业合同及成员范围。保留任务号、上游任务号、尝试号、原预留和相关订单、消费、退款及审计记录。对照下表检查依赖。

| 旧版内容 | 切换前后的处理 |
| --- | --- |
| 渠道 36、50、52、54、55、61 | 启动时禁用，编号保留。新建受支持的原生渠道并重新配置凭据，不能沿用旧账号凭据或把旧渠道直接改成通用类型。 |
| 普通渠道及类型 60 的扩展 | 旧设置中非空的 `task_plugin_key`、`task_extend_plugin_keys`、`request_plugins`、`plugin_config`、`plugin_routes` 会使渠道停用。核对原来的模型映射、过滤、脱敏和审核要求，在受支持的原生渠道上重新配置并测试。 |
| 全局、组级和按模型匹配的请求规则 | 请求与回复改写、内容检查、报告及外部回调全部失效。单独核对未显式绑定的渠道。需要这些检查的流量，在替代措施验证完成前保持关闭。 |
| 模型和报价 | 移除只由插件提供的模型和别名，复核两站目录、密钥限组及企业合同的锁价、浮动价和覆盖价。旧 `billing_setting.plugin_billing_expr`、`task_pricing_setting.*` 和用量函数 `u()` 不能用于新请求。清理原模型表达式并核对单位后重设普通价格，避免把任务美元金额直接当作普通计费表达式。 |
| 配置及资源 | 删除环境中的 `PLUGIN_*`、`TASK_PLUGIN_*`、`TASK_ARTIFACT_*`、`TASK_QUERY_LIMIT`、`TASK_TIMEOUT_MINUTES`、`TASK_POLL_MAX_FAILURES`、`TASK_PRICE_PATCH`。清理专用代理路径和旧上游清单中的 `plugin`、`login_secret`。旧开关、市场地址、请求实例、`TaskPublicAddress` 和插件权限不再生效。保留原生 Midjourney 使用的 `UPDATE_TASK`。 |
| 旧链接和客户端 | 移除插件管理、授权回调、厂商任务路径、`/v1/tasks`、`/v1/video/generations`、`/v1/videos`、任务产物和 `GET /v1/responses/{id}`。普通 Responses 创建、图片生成及编辑、Midjourney 仍走原生接口。 |

四服务切换使用[下方步骤](#切换与恢复流量)。升级保留旧表和原始账务。旧快照即使尚在有效期也不能启用、重投或回滚。首次启动后，在平台核对禁用渠道和模型权限组，预览并发布更高版本的完整配置。等个人站、企业站和 Relay 全部确认，再测试原生模型的普通请求、流式、长连接和 Midjourney。核对消费与失败退款各只入账一次。

**人工核账**　对照两站的 `tasks`、旧 `task_dispatches`、钱包和订阅预扣、企业预留与流水、Relay 的未确认回执和供应商账单。旧插件任务停止轮询和结算。对结果不明、缺少用量或金额不符的记录，按站点、尝试号及上游单号逐笔留存证据和审核结果。确认实际交付前保留原预留，不重发、不自动退款、不重复扣费。普通请求的回执补收与原生任务的轮询仍独立运行。

旧库、历史配置和备份可能含脚本与凭据，限制读取权限。到原供应商处撤销不再使用的凭据。不要按文件名前缀清理 `RELAY_STATE_DIR`，其中还保存已轮换的 Codex 凭据及未核对回执。回退时按[恢复](#恢复)还原同一时点的程序、数据库和状态目录。

### 切换与恢复流量

从 v1.0.0、v1.1.0 或 v1.1.1 升级时沿用已初始化的分域数据库。自 v1.1.0 起，个人站登录、刷新和资料接口不再返回 `role`，须同步更新客户前端和自建客户端。安排维护窗口，按以下顺序操作。

1. 核对同版 Release 的签名、镜像摘要和客户静态包校验和。暂停外部流量，等待在途请求完成，在原安装目录执行 `docker compose stop platform retail enterprise relay`，备份各库、`.env`、证书、配置、`compose.yaml` 和 `state/`。
2. 在原 Compose 配置中只换用新版四服务镜像摘要，保留站点、挂载、数据库和运行账号配置。先替换两站客户静态包并刷新静态资源缓存。平台与个人站管理命令格式已变更，四服务须使用同一版本。在原目录运行 `docker compose up -d platform retail enterprise relay`。
3. 按[分域切换验收](#分域切换验收)检查服务、登录、配置版本和测试调用，确认后恢复流量。手动回退默认关闭。

发布包中的 `compose.yaml` 固定了镜像摘要（离线导入后为版本标签），修改 `.env` 的 `NEW_API_IMAGE` 只对保留变量引用的仓库模板生效。已有安装不要再次执行 `install.sh` 或 `domain-init`。

## 恢复

先在原安装目录检查 `docker compose ps` 和 `docker compose logs platform retail enterprise relay`，确认失败服务、数据库归属及证书有效期。停写后使用匹配的应用版本、配置、数据库卷和 `state/` 恢复，保留 `.env` 中的项目名。企业业务库和资料库须处于同一恢复点。不要把旧版程序接入 1.0.0 数据库。已初始化的 PostgreSQL 卷沿用创建时的密码，修改环境文件不会重置库内密码。核对备份之后的支付、任务和待确认回执，避免漏账或重复入账。按[分域切换验收](#分域切换验收)逐站检查后再恢复流量。

单个企业异常时，可先暂停该企业的新调用，保留在途处理、退款和只读对账。补单前核对支付平台结果，只处理已确认付款的订单。

## 0.8 及以前版本的运维存档

旧环境参考[固定版本的 v0.8.0 部署指南](https://github.com/Victor-Tau/new-api/blob/v0.8.0/docs/deployment/deployment.md)和对应版本的[更新日志](../../CHANGELOG.md)。维护旧实例时固定原版本的镜像和配置，避免拉取 `latest`。旧版单容器命令与数据升级步骤不能用于 1.0.0。

## 维护者发布

版本记录在 [release/version.json](../../release/version.json)。首次发版在受控环境生成一次 Ed25519 私钥（`openssl genpkey -algorithm ED25519`），将 PEM 保存为 GitHub Actions 的 `RELEASE_SIGNING_KEY`，安全备份并长期复用。私钥不进入仓库或容器。确保 GHCR 软件包与 GitHub Releases 均公开可读。

在最新的 main 上先执行 `scripts/publish --check <tag>`，确认后执行 `scripts/publish <tag>`。脚本归档更新日志，创建提交和标签并原子推送。检查与正式发布应使用相同参数。

- [发布脚本](../../scripts/publish)默认将 `minimum_version` 设为 `v1.0.0`，拒绝更早的起点以及对 `v1.0.0` 使用 `--rollback-safe`。协同更新同时检查最低版本和客户静态包签名，见[接入步骤](#接入四服务在线更新)。
- 受更新进程管理时，第 1 版签名清单保留 `rollback_safe: true`，用于候选进程未就绪时尝试恢复原程序。就绪前的迁移和写入需兼容受支持的上一版本，破坏性变更应分阶段实施。
- 新签名字段 `manual_rollback_safe` 默认关闭。仅当最低版本至上一版本的应用能读取新版运行后写入的数据与配置时，才用 `--rollback-safe` 开放手动回退。旧清单缺少此字段时沿用原有回退声明。手动回退权限不影响在线安装。
- 应在发布前复核[安装脚本](../../scripts/domain-stack)的镜像版本检查与目标标签一致。

如需先部署再公开正式版，在检查与发布命令中都加入 `--stage`。工作流完成签名后创建草稿，版本镜像可按摘要拉取。校验草稿签名和镜像，完成目标服务器部署与健康检查后，用 `gh api -X PATCH repos/Victor-Tau/new-api/releases/草稿编号 -f tag_name=版本标签 -f name="verified sha256:完整镜像摘要" -F draft=true` 确认，务必显式传递原标签。同一工作流会恢复版本标题、公开 Release 并推进 latest。等待超过一小时或校验失败时保留草稿，请勿确认未通过验收的版本。若工作流已停止，先核对并确认原草稿，再从 main 手动触发 release.yml，填写原 tag 和 resume_digest，复核签名并继续发布原资产。

在 [发布工作流](../../.github/workflows/release.yml) 中手动留空标签和恢复摘要可演练编译。演练使用临时版本，跳过密钥读取、签名、镜像推送和发版。

[组件工作流](../../.github/workflows/release-parts.yml)在 main 上并行预热 Go 包和两个 Rust 组件的第三方依赖。推送标签时无需等待本次预热，工作流可复用编译器和构建参数相容的旧缓存，缺失的依赖在当前提交上补编。预热不会生成正式程序或读取签名密钥。

正式发布并行构建两套前端、Rust 网关、共享 Relay 和 TokenKit，同时准备 Go 依赖。更新策略和 TokenKit 对照测试在[选择的测试环境](./local-development.md#选择测试环境)中完成。组装任务只接收本次运行中与标签提交一致的组件，下载时校验摘要。客户前端单独交给发布任务，不参与链接。全部组件与组装校验均成功后才开始发布。工作流只链接一次应用，使用同一个二进制制作 Linux amd64 镜像和在线更新包。校验版本、校验和及签名后，工作流自动创建 GitHub Release，上传安装器、镜像包、独立客户静态包和固定镜像摘要的 Compose 配置。只有正式版推进 latest。更换签名密钥后需要先手动更换镜像。

比较正式编译耗时时，从标签对应的工作流创建时间算到「Assemble and verify Linux amd64」步骤结束。另记首个任务启动时间、客户包完成时间和整个发布工作流结束时间。运行器排队计入总耗时，可单列说明。缓存命中情况见「Compile and verify Linux amd64」与两个 Rust 组件的日志。无标签演练和本机组件编译只能用于排查各阶段的耗时。
