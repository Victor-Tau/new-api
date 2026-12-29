# 系统架构

New API 是用 Go 编写的 AI API 网关：对外提供统一的模型接口，对内管理渠道、用户、额度和日志。React 控制台编译后内嵌进同一个二进制文件。

## 模块职责

| 位置 | 职责 |
| --- | --- |
| `main.go` | 加载 `.env`、初始化资源、注册后台任务、启动 HTTP 服务 |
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

## 模型请求链路

以 `POST /v1/chat/completions` 为例：

1. [中转路由](../../router/relay-router.go)先检查系统负载。启用全局并发限制时，`ChatAdmission` 在 API 令牌鉴权和模型请求限流之前分配名额，处理器结束时释放。
2. `middleware.Distribute` 解析模型名，检查令牌的模型与分组权限，按[请求过滤规则](../guides/channel-settings.md#渠道请求过滤)、优先级和权重选择渠道。若启用用户或渠道并发限制，`ChatTargetAdmission` 在选路后检查名额，超限时直接拒绝。
3. `controller.Relay` 调用 `relay.PrepareRequestBilling` 估算费用并按需预扣，再把请求交给对应的中转处理器。失败时根据错误类型和剩余重试次数决定是否重新选路。
4. 处理器应用模型映射，按需用 `relaykit/` 转换协议，再由 `relay/channel/` 的适配器请求上游。
5. 响应返回客户端后，`service/` 按实际用量结算，并写入使用日志。

`GET /v1/responses`（WebSocket）在收到首个 `response.create` 事件后才选择渠道，限流按事件执行。

任务类请求（`/v1/tasks/{pluginKey}` 和插件声明的路由）由 JavaScript 插件构造上游请求，提交后由后台任务轮询并结算。

## 数据存储

| 存储 | 说明 |
| --- | --- |
| 主数据库 | 仅支持 PostgreSQL 9.6 及以上版本。必须设置 `SQL_DSN`，启动时自动迁移表结构 |
| 日志数据库 | 默认与主库共用。设置 `LOG_SQL_DSN` 后使用独立的 PostgreSQL 连接池 |
| Redis | 可选；用于共享缓存和限流。启用后内存缓存会自动开启 |

## 单实例运行

数据库迁移和后台任务由同一个网关进程执行。系统任务保存执行状态并防止并发重复启动。配置与渠道缓存按 `SYNC_FREQUENCY` 定期刷新。

## 内嵌资源

以下文件通过 `//go:embed` 编译进二进制。移动或改名前必须同步修改对应的 Go 文件：

| 资源 | 声明位置 |
| --- | --- |
| `web/dist`、`web/dist/index.html` | `main.go` |
| `web/public/email-assets/*.png` | `web/email_assets.go` |
| `service/email_templates/email.html` | `service/email_template.go` |
| `plugins/tasks/` | `plugins/embed.go` |
| `pluginkit/v1.schema.json`、`pluginkit/v1.d.ts` | `pluginkit/host.go` |
| `i18n/locales/*.yaml` | `i18n/i18n.go` |
| `common/log_text.zh-CN.json` | `common/log_text.go` |
| `common/limiter/lua/rate_limit.lua` | `common/limiter/limiter.go` |
| `internal/cprgateway/remote.sh` | `internal/cprgateway/ssh.go` |
| `internal/cprgateway/dist/cpr-transfer` | `internal/cprgateway/package.go`，仅在启用 `cpr_gateway` 构建标签时嵌入 |

`web/dist` 不进入 Git。[GitHub Actions](../deployment/local-development.md) 先编译前端，再将产物嵌入网关。仅检查后端时，CI 在运行器上创建占位文件。

## 版本号

根目录的 `VERSION` 保留为空文件。发布流程检查标签与 `release/version.json` 一致后，将版本编译进应用。控制台读取运行版本，部署和更新方式见[部署指南](../deployment/deployment.md)。
