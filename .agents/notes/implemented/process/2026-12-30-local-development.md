# Agent Note: 开发机先验证，GitHub Actions 复核多库和发布

Status: implemented

## Problem

开发机有足够资源运行各模块的编译和单测。若每轮检查都依赖远端运行器，未获推送授权时连类型错误也无法在提交前确认。正式版还需要签名密钥和可复核的构建来源。

分散在对话和拉取请求中的需求容易遗漏。每修一个小问题就发版，会重复执行构建、签名和部署。即使集中更新时能找到全部需求，也需要判断哪些已经验收，哪些仍需处理。

## Decision

[仓库规则](../../../../AGENTS.md)统一规定动手前的检索、登记、改动范围和完成前的验证。所有需求和问题先在[清单](../../../../issue.md)查重。新事项可合并在一次只改清单的提交中，立即处理的事项同样先登记。集中更新时按编号核对验收条件，保留受阻原因和未通过项。仅登记时不构建或发布。通过验证后按影响范围写入[更新日志](../../../../CHANGELOG.md)，正式发布后在清单中回填版本。

[登记检查](../../../../scripts/verify_issues.py)在本地对照 HEAD 核对本次编号。[持续集成](../../../../.github/workflows/verify-notes.yml)在拉取请求和推送到 main 时逐个检查实施提交。提交消息引用的每个编号都必须已存在于父提交的清单，不能在同一个提交补登记。合并时两侧的提交分别检查，合并结果须保留双方编号。双亲合并用 `--remerge-diff` 识别合并时额外写入的改动。仅维护清单和[发布脚本](../../../../scripts/publish)自动生成的版本元数据提交无需再关联实施编号。

只有 `issue.md` 改动时，[常规 CI](../../../../.github/workflows/ci.yml) 和 [CPR 验证](../../../../.github/workflows/cpr.yml) 跳过自动编译。登记和笔记校验仍在拉取请求与 main 推送时执行。

开发时按[本地验证步骤](../../../../docs/deployment/local-development.md#本地验证)检查 Go 各模块、Rust 和前端。[makefile](../../../../makefile) 允许在开发机运行测试、编译组件和启动开发服务。Linux 正式版的依赖预热和组装仍由 GitHub Actions 执行。

[前端构建](../../../../web/rsbuild.config.ts)按部署位置分别生成两个目录。平台将 `web/dist` 嵌入程序，从站点前缀加载资源。个人与企业各自托管 `web/customer-dist`，资源相对本站根路径加载。客户开发服务器的内置代理只覆盖部分个人站接口，企业路径和来源隔离要通过实际的同源代理验证。

[邮件插图](../../../../web/email_assets.go)和[平台控制台](../../../../web/console.go)属于同一个 Go 包。即使测试只经服务层引用邮件，也需要匹配 `dist` 的嵌入文件。后端、多库、传输验证和[依赖预热](../../../../.github/workflows/release-parts.yml)各自从干净检出创建空的 `web/dist/index.html`。正式组装只接收同次工作流的真实前端产物，仍检查两个入口页非空。

获授权推送后，按提交 SHA 核对 [CI](../../../../.github/workflows/ci.yml) 的多库结果。[发布工作流](../../../../.github/workflows/release.yml) 在同一次运行中构建、签名和发布正式版。开发机无需持有发布密钥。

## Alternatives considered

- 直接在更新日志的「未发布」中登记问题，发版时只需查看一处。但[发布工作流](../../../../.github/workflows/release.yml)从更新日志提取版本说明，尚未解决的问题容易被当作已交付的修复。
- 只核对拉取请求最终版本的清单可以减少提交数，但无法发现最后一次提交才补登记的情况，也无法逐项核对中途的改动。
- 集中在托管运行器上执行所有检查，维护者只需维护一套工具链。代价是每轮调试都依赖推送权限和远程排队，即使只是验证一个独立模块。
- 复用开发机上的二进制可省去一次构建，但无法从发布任务核对程序、客户前端和签名清单是否对应同一标签提交。

## Consequences

多个事项可以共用一次正式构建。合并时要保留新编号先登记、后实施的提交顺序。检查能核对 Git 历史中的顺序，无法判断实际编辑时间或编号与业务内容是否相符。后者由[拉取请求](../../../../.github/PULL_REQUEST_TEMPLATE.md)逐项复核。

开发者可以在提交前修复编译和单测错误，也要维护本地工具链与隔离测试库。本地单库结果无法覆盖 CI 的 PostgreSQL 版本矩阵、独立日志和[分域空库初始化](../architecture/2026-12-30-domain-migration.md)，验证记录须分开列出两者。

## Verification

运行 `python3 scripts/test_verify_issues.py`，在临时仓库验证先登记后实施可通过，漏写编号、引用不存在的编号、同次补登记和删除旧条目均失败。用 `make verify-issues ISSUE_BASE=origin/main ISSUE_HEAD=HEAD` 复核本地提交区间。发版时按编号比对验证结果和版本说明。

在未设置 `GITHUB_ACTIONS` 的环境中，执行 `make build-all-web`，核对两个目录的 `index.html` 均非空。仅验证后端时可使用嵌入占位页，不能据此判断实际页面可用。用隔离的 PostgreSQL 运行 `make test`，确认四个 Go 模块都执行测试。用 `make build-tokenkit-rust` 和 Go 对照测试核对原生库。执行 `make assemble-linux-amd64` 应在组装前被拒绝。
