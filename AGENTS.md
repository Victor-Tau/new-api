# new-api 开发约定

本仓库基于 [QuantumNous/new-api](https://github.com/QuantumNous/new-api) 二次开发。保留项目名称、作者署名、[上游许可声明](NOTICE)与模块路径。删代码或合并上游前查阅[定制特性](docs/architecture/fork-features.md)。回复简洁，说明验证结果与未完成项。

## 每次任务必须先执行

1. **先查决策。** 动手前检索 `.agents/notes/` 中的现行笔记和拟改路径上的 `// Note:`、`# Note:` 锚点，顺着链接阅读相关决定。涉及计费或额度，先完整阅读[计费规则](.agents/rules/billing.md)。
2. **先登记再实施。** 所有需求和问题先在[待解决清单](./issue.md)和[已解决归档](./docs/issues.md)查重。重复事项沿用原编号。紧急修复、小改动和开发中发现的问题同样先登记。未登记不得实施。
3. **按指令选择范围。** 用户只提出事项、未要求实施时，只更新清单，不编译、不发版。收到「读取 issue.md，集中解决」时，按依赖顺序处理「下一版本」中的未解决事项。用户指定编号时只处理指定项。受阻项保留未勾选条件并说明原因，继续处理独立事项。
4. **限制改动。** 严禁修改无关模块，禁止在仓库遗留 `PLAN.md`、`TODO.md` 等临时文件。严禁自动 `git push`。集中更新不包含推送、发版或部署。
5. **同步决策。** 行为、架构边界、跨文件契约、配置或协议格式变化时，按[文档规范](.agents/rules/documentation.md)和[笔记技能](.agents/skills/write-notes-like-deepseek/SKILL.md)新增或就地更新 `.agents/notes/`。完全推翻旧决策时运行 `archive-agent-note.ts <旧路径> --superseded-by <新路径>`，严禁手动 `mv`。仅在影响用户或运维使用时同步更新 `docs/`。
6. **完成前验证。** 遵守下述构建约束，运行涉及包的单元测试、`make verify-notes` 和 `make check-anchors`，检查报告，全部通过后再标记完成。按编号报告验证结果和未完成项。

## 提交前检查登记

- 新事项放在根目录 `issue.md` 的「下一版本」中。按清单和归档中的最大编号递增，用 `### ISS-编号 标题` 作为三级标题，编号至少三位。列明状态、日期、范围、需求或脱敏后的复现信息，在「验收条件」下逐项列出复选框。保留其他协作者的条目。
- 新编号先单独提交 `issue.md`，可一次登记多项。每个实施提交的消息写明所涉及的全部 `ISS-编号`，保留登记提交与实施提交的先后顺序。
- 并行登记重号时，用独立的单父提交只修改自己未解决条目的三级标题编号，选用大于清单和归档最大号的新编号。提交正文按条目顺序逐行记录映射，格式为 `Issue-Renumber: ISS-018 -> ISS-101`。
- 实施时标为「处理中」，逐项记录验收结果。全部通过后，在同一次提交中将条目从根清单移至 `docs/issues.md`，保留编号、验收和验证记录，修正相对链接。无需发版的标为「已完成」，随版本交付的标为「待发布」，正式发布后在归档回填「已发布 v版本号」及发布验证。清单没有待解决事项时保留「下一版本」标题。
- 仅维护清单或归档时运行 `make verify-issues`。实施时将实际编号传给检查命令，例如 `make verify-issues ISSUES="ISS-001 ISS-002"`。检查失败时先核对登记，禁止借用无关编号。

## 本地开发与持续集成

- 测试阶段可选[本机测试或 GitHub 远程测试](docs/deployment/local-development.md#选择测试环境)。按用户指定的方式执行，未指定时优先本机。根据变更范围覆盖 Go 各模块、Rust、前端和数据库。选择本机时，在本机完成验收即可，无需另行触发或等待远程 CI。
- 仅推送已获授权的分支。选择远程测试时，通过 GitHub Actions 的 [CI](.github/workflows/ci.yml) 验证目标提交，按需运行 [CPR 验证](.github/workflows/cpr.yml)。记录所选环境、提交 SHA、实际结果和未覆盖项。两处都运行时分开报告。CI 和 CPR 验证不发布、不部署。
- 正式服务端构建和发布必须在[同一工作流](.github/workflows/release.yml)完成。按[维护者发布流程](docs/deployment/deployment.md#维护者发布)，从已同步的 main 运行 `scripts/publish --check <tag>` 和 `scripts/publish <tag>`，原子推送 main 与注释标签。只发布 Linux amd64 单实例 Docker 版。核对版本、签名、校验和、镜像及安装包。不得移动标签、覆盖已发布版本或泄露密钥。正式版默认支持在线升级。就绪前的迁移须允许恢复旧进程。仅在验证升级后的数据和配置可由旧版读取时使用 `--rollback-safe` 开放手动回退。

## 后端

- 遵循各模块的 go.mod。优先使用简明分支、标准库和 gofmt。根模块 JSON 编解码用 `common/json.go`，relaykit 用 `kitutil`，pluginkit 用自己的封装。业务代码只使用 encoding/json 的类型。
- relaykit、tokenkit、pluginkit 独立于根模块和工作区。tokenkit 不依赖 relaykit，pluginkit 通过 `Configure` 接收配置。改动模块或公开接口后在模块目录验证 `GOWORK=off go build ./...`。
- 运行、开发、迁移、测试及 CI 的主库和日志库统一使用 PostgreSQL。测试使用隔离的 PostgreSQL 实例，禁止引入其他数据库方言或替代驱动。优先用 GORM，主键交给 ORM，行锁用 `lockForUpdate(tx)`，保留字引用用 `commonGroupCol`、`commonKeyCol`。避免用布尔列默认值代替业务规则。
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
- 不修改 Git 配置。提交前核对变更范围和验证记录。
