# 系统架构

New API 是用 Go 编写的 AI API 网关：对外提供统一的模型接口，对内管理渠道、用户、额度和日志。管理控制台内嵌在平台程序中，两个客户站使用独立部署的 React 前端。

## 独立运行入口

1.0.0 提供[平台、个人、企业及共享模型服务](../deployment/environment-variables.md#分域运行)，由各自的运行账号和数据库归属记录限定唯一写入者。平台只处理管理会话，通过双向 TLS 向所属站点提交管理命令和发布配置。客户站只提供 API。个人服务独立管理支付和订阅，企业服务继续成对维护主体与资料。共享执行服务只接收受限方案，原站负责资金。

安装只接受[全新的独立数据库](../deployment/deployment.md#业务域分库)。模型服务按发布版本加载渠道和插件，验证本地凭据后调用适配器。客户前端独立部署，内嵌页面仅供平台使用。

### 系统架构图

在平台「数据看板 → 系统架构」查看四个服务之间的调用次数，点刷新可重新读取。各节点列出主要模块和数据存储。左上角图例中的灰色虚线表示管理、配置发布和渠道操作，蓝色实线表示个人和企业服务发往共享模型服务的请求。各条线从发起服务启动时开始累计，重启该服务会清零它发出的计数。

一次模型请求可能产生方案、执行、回执等多次内部调用。失败和重试分别计数，WebSocket 每次握手计一次。查看架构图本身不计入。核对客户用量请查看[请求日志](#管理请求日志)。

有个人或企业请求日志权限的管理员可以查看相应站点，平台到模型服务的连线还需要渠道查看权限。缺少权限或原站暂不可用时，图上会显示相应提示。数字 0 表示该连线尚无调用。

### 管理请求日志

个人和企业的 `logs` 表各归原站管理。企业日志从账本事件投递，按唯一事件编号去重，按企业、用户、有效资料版本补齐用户名。未产生扣费流水的已认证模型请求也记录请求标识和结果。平台仅保存管理审计，查询时按权限向原站读取已脱敏记录。跨库记录使用来源与日志编号共同标识，用户还需区分站点和企业。

[聚合查询](../../controller/platform_logs.go)按时间倒序、来源、站内编号倒序归并。单次查询固定各自的最大编号，深页分别定位两侧偏移。导出按游标分批读取，每批最多 100 条。查询依赖时间与编号、站点与用户、企业与成员等组合索引。单站离线会标出缺失来源，全部离线或导出不完整时返回失败。

## 模块职责

| 位置 | 职责 |
| --- | --- |
| `main.go` | 选择服务或初始化命令，运行入口位于 `internal/siteapp/` |
| `router/` | 路由注册：管理 API、模型中转、任务、插件路由和前端静态资源 |
| `middleware/` | 鉴权、限流、渠道分发、审计、可信代理 |
| `controller/` | 请求处理：管理接口、中转入口、支付回调 |
| `service/` | 业务逻辑：渠道选择、计费结算、会话、邮件、任务轮询；`service/authz/` 是基于 Casbin 的授权 |
| `model/` | GORM 数据模型、迁移和缓存 |
| `relay/` | 上游中转；`relay/channel/` 下每个目录对应一类上游适配器 |
| `setting/` | 运行时可修改的系统配置 |
| `common/`、`constant/`、`types/`、`dto/` | 公共工具、常量和类型 |
| `oauth/` | OAuth/OIDC 登录提供方 |
| `i18n/` | 后端文案（英语、简体中文） |
| `logger/` | 日志输出 |
| `pkg/` | 内部库：计费表达式、插件注册与路由、缓存、模型映射、性能指标等 |
| `internal/cprtransfer/`、`internal/cprgateway/` | 类型 65 的专属传输与远程网关管理。独立 Rust 网关见 [cpr-transfer](../../cpr-transfer/README.md) |
| `internal/update/` | 单实例 Docker 部署的在线更新与回退 |
| `plugins/tasks/` | 内置 JavaScript 任务插件 |
| `web/` | React 控制台 |
| `electron/` | 桌面端封装 |
| `e2e/` | 跨层测试 |

三个独立的 Go 模块通过根 `go.mod` 的 `replace` 引用，必须能脱离根模块单独构建：

| 模块 | 职责 |
| --- | --- |
| [`relaykit/`](../../relaykit/README.md) | 协议 DTO 与协议转换 |
| [`tokenkit/`](../../tokenkit/README.md) | 文本和图片 Token 计数与估算。Linux amd64 发布版通过 Rust 加速文本处理，详见[中转性能分析](./relay-performance.md) |
| [`pluginkit/`](../../pluginkit/README.md) | 插件 API v1 契约与 JavaScript 执行层 |

## 站点与账号

[站点分发](../../router/site.go)在 Gin 匹配前解析请求路径首段，按登记表确定站点，再按站点类型和路由模板检查入口。外部请求必须带站点路径，内部协议和上游路径沿用原格式。反向代理须保留首段和原始编码。

| 入口 | 用途 |
| --- | --- |
| `/platform/` | 安装引导、渠道和用户管理、企业开户、模型组、合同发布及资金操作。健康探针使用 `GET /platform/api/status` |
| `/retail/` | 默认个人站，保留个人令牌、余额、订阅、VIP、邮箱优惠、返利及发票申请 |
| `/acme/` | 专属路径为 `acme` 的企业。企业管理员和员工使用各自的企业账号，可用模型及价格取决于合同和授权 |

[账号与凭据检查](../../model/site_binding.go)会核对请求站点、用户及成员归属。平台管理员账号只用于管理。个人用户账号与平台管理员分别创建，凭据与会话独立。企业账号只属于一家企业。详见[企业多租户与模型分组](./enterprise-multi-tenancy.md)和[用户鉴权与登录会话](./authentication.md)。

## 模型请求链路

以个人站 `POST /retail/v1/chat/completions` 为例，站点分发后进入以下处理流程。

1. [中转路由](../../router/relay-router.go)先检查系统负载。启用全局并发限制时，`ChatAdmission` 在 API 令牌鉴权和模型请求限流之前分配名额，处理器结束时释放。
2. `middleware.Distribute` 解析模型名，检查令牌的模型与分组权限，按[请求过滤规则](../guides/channel-settings.md#渠道请求过滤)、优先级和权重选择渠道。若启用用户或渠道并发限制，`ChatTargetAdmission` 在选路后检查名额，超限时直接拒绝。
3. [原站](../../controller/shared_relay.go)按已发布版本向模型服务申请单渠道方案，估算费用并预留额度，保存尝试与结算编号。
4. [模型服务](../../internal/sharedrelay/native.go)复核方案与版本，按需转换协议，通过渠道适配器请求上游并返回用量回执。
5. 原站按回执结算并写入使用日志。执行结果不明确时保留预留，等待补取回执或人工核对。

`GET /retail/v1/responses`（WebSocket）在收到首个 `response.create` 事件后才选择渠道，限流按事件执行。

个人站任务请求（`/retail/v1/tasks/{pluginKey}` 和带个人站前缀的插件路由）由 JavaScript 插件构造上游请求，提交后由后台任务轮询并结算。

企业请求另行检查[合同、成员、Key 和模型组](../../model/organization_authorization.go)。[企业计费](../../service/organization_funding.go)在接入上游前联合预留企业钱包、成员周期和 Key 额度，结算沿用请求快照。企业异步任务通过 `/{org}/v1/tasks/{pluginKey}` 提交，后台按原企业、周期和价格处理。开放的企业协议见 [API 接入](../guides/api-endpoints.md)。

## 数据存储

| 存储 | 说明 |
| --- | --- |
| 主数据库 | 仅支持 PostgreSQL 9.6 及以上版本。各业务域设置独立的 `SQL_DSN`，企业另配 `ORG_SQL_DSN`。初始化命令负责建表，运行进程只核对归属和版本 |
| 日志数据库 | 默认与主库共用。设置 `LOG_SQL_DSN` 后使用独立的 PostgreSQL 连接池 |
| 企业流水 | 主库追加 `organization_ledger` 记录作为对账依据。[日志投递](../../model/organization_log.go)可分别向 SQL 日志库和可选的 ClickHouse 镜像补写消费及退款事件 |
| Redis | 分域服务禁用 Redis 和共享渠道缓存 |

## 单实例运行

每个服务独立运行一个实例。系统任务保存状态并使用租约防止重复执行。平台发布配置后分别核对三个服务的回执。原站定期检查待确认的执行结果，模型服务重启后从持久目录恢复配置和执行回执。

## 内嵌资源

以下文件通过 `//go:embed` 编译进二进制。移动或改名前必须同步修改对应的 Go 文件：

| 资源 | 声明位置 |
| --- | --- |
| `web/dist`、`web/dist/index.html` | 常规构建由 `web/console.go` 嵌入，正式发布经 `internal/releasebundle/assets.go` 嵌入 |
| `web/public/email-assets/*.png` | `web/email_assets.go` |
| `service/email_templates/email.html` | `service/email_template.go` |
| `plugins/tasks/` | `plugins/embed.go` |
| `pluginkit/v1.schema.json`、`pluginkit/v1.d.ts` | `pluginkit/host.go` |
| `i18n/locales/*.yaml` | `i18n/i18n.go` |
| `common/log_text.zh-CN.json` | `common/log_text.go` |
| `common/limiter/lua/rate_limit.lua` | `common/limiter/limiter.go` |
| `internal/cprgateway/remote.sh` | `internal/cprgateway/ssh.go` |
| `internal/cprgateway/dist/cpr-transfer` | `internal/cprgateway/package.go`，启用 `cpr_gateway` 时嵌入。正式发布同时启用 `release_bundle`，由 `internal/releasebundle/assets.go` 嵌入 |

`web/dist` 不进入 Git。[本地开发](../deployment/local-development.md#本地验证)和发布时先编译前端，再将产物嵌入网关。仅检查后端时可沿用 CI 的占位文件。

## 版本号

根目录的 `VERSION` 记录当前版本。发布流程检查标签与 `release/version.json` 一致后，将版本编译进应用。控制台读取运行版本，部署和更新方式见[部署指南](../deployment/deployment.md)。
