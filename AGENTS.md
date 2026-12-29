# new-api 开发约定

本仓库基于 [QuantumNous/new-api](https://github.com/QuantumNous/new-api) 二次开发。保留项目名称、作者署名、许可证与模块路径。删代码或合并上游前查阅[定制特性](docs/architecture/fork-features.md)。回复简洁，说明验证结果与未完成项。

## Remote builds only (mandatory)

- 本地仅编辑、静态检查和使用预编译工具。所有编译、测试、基准、类型检查、开发服务器及镜像构建都在推送后由 GitHub 托管的 Actions 执行，禁止本地、容器内或自托管运行器代编译。
- 仅推送已获授权的分支。用 [CI](.github/workflows/ci.yml) 或 [CPR 验证](.github/workflows/cpr.yml) 检查对应提交，确认 SHA 和各项结果。验证不发布、不部署。详见[开发指南](docs/deployment/local-development.md)。
- 正式服务端构建和发布必须在[同一工作流](.github/workflows/release.yml)完成。按[维护者发布流程](docs/deployment/deployment.md#维护者发布)，从已同步的 main 运行 `scripts/publish --check <tag>` 和 `scripts/publish <tag>`，原子推送 main 与注释标签。只发布 Linux amd64 单实例 Docker 版。核对版本、签名、校验和、镜像及安装包。不得移动标签、覆盖已发布版本或泄露密钥。正式版默认支持在线升级。就绪前的迁移须允许恢复旧进程。仅在验证升级后的数据和配置可由旧版读取时使用 `--rollback-safe` 开放手动回退。

## 后端

- 遵循各模块的 go.mod。优先使用简明分支、标准库和 gofmt。根模块 JSON 编解码用 `common/json.go`，relaykit 用 `kitutil`，pluginkit 用自己的封装。业务代码只使用 encoding/json 的类型。
- relaykit、tokenkit、pluginkit 独立于根模块和工作区。tokenkit 不依赖 relaykit，pluginkit 通过 `Configure` 接收配置。改动模块或公开接口后在模块目录验证 `GOWORK=off go build ./...`。
- 主库与日志库仅用 PostgreSQL。优先用 GORM，主键交给 ORM，行锁用 `lockForUpdate(tx)`，保留字引用用 `commonGroupCol`、`commonKeyCol`。避免用布尔列默认值代替业务规则。
- 数据库变更须用真实 PostgreSQL 验证并记录版本、命令与结果。测试库用 `internal/testdb` 隔离。迁移需覆盖新库和上一发布版升级，重复启动并检查数据、索引、约束与独立日志库。涉及版本差异时验证最低支持版本。
- CPR 专属传输只供类型 65 使用，其他渠道保留原有行为。新增渠道检查 StreamOptions。转发 DTO 可选标量用指针与 omitempty，区分缺省和显式零值。
- 修改或审查任务插件及其宿主前通读 [API v1](pluginkit/v1.md)。同步 schema 和类型声明。数值计费描述写计费对象和单价，单位写在 unit，核对双语含义。
- 在规划、修改或审查计费、价格、用量、倍率及其输入校验、预扣、结算、退款或消费日志前，完整阅读并遵守[计费规则](.agents/rules/billing.md)。涉及表达式再读[表达式规范](pkg/billingexpr/expr.md)。
- 认证相关工作先查阅最新稳定版 [OWASP ASVS](https://owasp.org/www-project-application-security-verification-standard/) 和适用的[认证与会话指南](https://cheatsheetseries.owasp.org/)。服务端强制校验，保护凭据、会话及恢复路径，审计不记录秘密。覆盖失败、过期、重放及绕过场景，记录依据和验证缺口。
- 测试以可观察行为为准，显式初始化状态，优先扩展现有用例。小改动最多新增一个测试文件。用 testify/require 做前置和致命断言，assert 检查其余结果。

## 前端与翻译

- 编辑界面先读 [web/AGENTS.md](web/AGENTS.md) 和项目 shadcn-ui 技能，检查共享业务组件及调用处。优先复用或扩展，新增通用实现须说明缺口。使用 Bun、已有数字与金额格式化工具，传入 Intl 的语言先经 `toIntlLocale`。
- 控制台及其 API 消息使用英文原文作键，同步 en、zh 词典。后端客户端消息、邮件和通知使用 i18n，服务端日志用 common.LogText 并维护中文翻译。持久化消息使用 common.Message。

## Changelog

- 用户可见变更同步写入 [CHANGELOG.md](CHANGELOG.md) 的「未发布」，使用简体中文，升级操作和破坏性变更置顶。归档交给发布脚本。
- 脚本放在 scripts/ 并登记到其 README，部署示例放在 deploy/。变更环境变量同步[环境变量文档](docs/deployment/environment-variables.md)和示例。未经请求不新增 docs/ 文件，禁止在 plugins/ 下添加文档。
- 移动或删除文件先核对引用、嵌入资源、构建与部署配置。保留 VERSION。不要提交日志、备份、草稿或生成物。
- 创建 Issue 或 PR 前核对历史贡献者身份，不改 Git 配置。非核心贡献者创建 PR 须披露 AI 辅助。项目所有者的 PR 使用对应语言的常规模板，核心贡献者的 Issue 自行撰写。其余情况遵循 [GitHub 检查清单](.agents/github/CHECKS.md) 和相应代理模板。

文档与非平凡决策遵循[文档规范](.agents/rules/documentation.md)和[笔记技能](.agents/skills/write-notes-like-deepseek/SKILL.md)，提交前运行 `make verify-notes`。
