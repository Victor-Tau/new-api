# 本地开发与持续集成

测试阶段可以选择本机或 GitHub Actions。正式版本单独走[发布流程](#正式发布)。详见[仓库规则](../../AGENTS.md#本地开发与持续集成)、[前端规范](../../web/AGENTS.md#316-构建与部署)和[决策记录](../../.agents/notes/implemented/process/2026-12-30-local-development.md)。

## 选择测试环境

按任务指定的环境执行。未指定时优先使用本机。两种方式都按改动范围核对验收条件，记录提交 SHA、测试结果、跳过项和未覆盖项。

| 方式 | 适用场景 | 验收依据 |
| --- | --- | --- |
| [本机测试](#本地验证) | 需要快速反馈、远程排队或代码尚未推送 | 运行下方相应命令，记录工具和测试库版本。通过后即可完成测试阶段，无需触发或等待远程 CI。 |
| [GitHub 远程测试](#推送后的验证) | 需要托管运行器、PostgreSQL 版本矩阵或可共享的运行记录 | 在获授权的分支上触发 CI，核对目标 SHA、各分片和矩阵结果，附运行链接。 |

选择本机时，只报告实际运行的数据库版本和测试范围。切换环境后，排队、取消或跳过的任务不计为通过。已有失败需要说明原因并针对同一问题复测。两处均运行时分别记录。推送或拉取请求可能自动触发检查，仓库已有的分支保护规则继续生效。

## 本地验证

以下命令从仓库根目录执行，按改动范围选用。前端使用 Bun，笔记校验需要 Node.js 和 npx。Go 版本以各模块的 `go.mod` 为准。若系统 Go 较旧，可在根目录执行 `export GOTOOLCHAIN="$(go env GOVERSION)"`，让独立模块和 Cargo 调用的 Go 沿用根模块选定的工具链。

### 前端

```bash
(cd web && bun install --frozen-lockfile && bun check -b && bun run test)
```

与其他编译任务并行时，可在 `web/` 下用 `bun run test --maxWorkers=4` 限制并发。修改 TypeScript 或 TSX 后还要检查涉及文件的 lint 和格式。在 `web/` 运行 `bun run dev` 启动 Rsbuild。仓库根目录的 `make build-all-web` 使用锁定依赖，依次运行 `build` 和 `build:customer`。平台使用 `web/dist`，个人和企业前端分别部署同一个 `web/customer-dist`。

### Go

统一入口和 `cmd/platform` 通过 [Go embed](../../web/console.go) 嵌入 `web/dist`。运行平台前先执行 `make build-web`。后端构建和 `make test` 也会编译嵌入包，仅检查后端时可创建占位页。四进程验证要求 `index.html` 非空。占位页无法用于登录或管理。

```bash
mkdir -p web/dist
if [ ! -s web/dist/index.html ]; then
  printf '<html><head></head></html>' > web/dist/index.html
fi
(
  set -e
  export GOWORK=off
  for module in . relaykit tokenkit; do
    (cd "$module" && go vet ./... && go build ./...)
  done
)
```

`make start-api` 默认运行 `go run . platform`。可用 `make start-api NEW_API_SERVICE=retail` 选择单个角色。该命令需要预先[初始化独立数据库](./deployment.md#业务域分库)并配置[服务环境](./environment-variables.md#分域运行)。编译命令不会自动创建数据库。使用 Docker 联调见[开发镜像](#使用开发镜像)。

独立模块可在各自目录运行 `GOWORK=off go test ./...`。运行三个模块的 `make test` 时，先准备仅供测试的 PostgreSQL 数据库，并用 `TEST_POSTGRES_DSN` 传入连接地址。[internal/testdb](../../internal/testdb/postgres.go) 要求地址为回环 IP、库名以 `_test` 结尾，测试账号须能创建和删除 schema。示例假定已创建 `newapi_test` 并配置好本机认证。

```bash
TEST_POSTGRES_DSN='postgres://127.0.0.1:5432/newapi_test?sslmode=disable' make test
```

涉及数据库行为的改动须在隔离的 PostgreSQL 实例上验证，覆盖日志共用主库和独立日志库两种配置。记录版本、命令和结果。涉及分域启动或共享模型服务时，按[企业站验证](#企业站验证)准备额外的空库。

### Rust

使用支持 Rust 2024 的稳定工具链、C 编译器、GNU binutils 和 OpenSSL 命令行。在 Linux amd64 上分别检查[独立 CPR 网关](../../cpr-transfer/README.md)、[共享 Relay](../../internal/sharedrelay/engine/Cargo.toml) 和 [TokenKit](../../tokenkit/README.md#rust-分词)。重建静态库后再运行 Go 对照测试。发布前在所选测试环境验证更新策略与原生组件，发布工作流负责构建组件和校验成品。

```bash
(cd cpr-transfer && cargo test --locked)
(cd tokenkit/rust && cargo test --locked)
(cd internal/sharedrelay/engine && cargo fmt --check && cargo test --release --locked)
make build-tokenkit-rust build-shared-relay
CGO_ENABLED=1 GOWORK=off go test -tags relay_rust,tokenkit_rust,netgo,osusergo -ldflags '-extldflags=-static' -count=1 ./internal/mesh ./internal/sharedrelay
GOWORK=off go test -count=1 ./internal/update
(cd tokenkit && CGO_ENABLED=1 GOWORK=off go test -tags tokenkit_rust,netgo,osusergo -ldflags '-extldflags=-static' -count=1 ./...)
```

默认 `go test` 使用 Go 开发实现。测试实际发布路径时，加 `-tags relay_rust` 启用 Rust 执行引擎。两站联调先准备独立的 `newapi_test` 与 `organization_users_test` 数据库，设置 `TEST_POSTGRES_DSN` 指向前者，运行 `TEST_DOMAIN_DATABASES=1 go test -count=1 -tags relay_rust -run '^TestShared(RelaySite|Socket)Cutover$' ./router`。压测见[共享 Relay 对照](../architecture/relay-performance.md#共享-relay-对照)。

### 文档

提交前运行 `make verify-notes`。改动锚点时运行 `make check-anchors`，检查源码指向笔记的引用。Markdown 文件路径和标题链接须另行核对。

## 推送后的验证

选择 GitHub 远程测试时，仅推送已获授权的分支。通过拉取请求触发 [CI](../../.github/workflows/ci.yml)，也可以在已推送的分支上手动运行。下例用于当前分支已经与远端同步的情况。核对输出中的 `headSha` 与目标提交一致，再将 `RUN_ID` 替换为对应的 `databaseId`，查看[各项结果](#检查范围)。

```bash
branch=$(git branch --show-current)
gh workflow run ci.yml --ref "$branch"
gh run list --workflow ci.yml --branch "$branch" --commit "$(git rev-parse HEAD)" --json databaseId,headSha,status,conclusion,url
gh run watch RUN_ID --exit-status
```

普通分支推送不会生成独立的服务端安装包。推送到 `codex/cpr-transfer` 会运行 [CPR 验证](../../.github/workflows/cpr.yml)，通过临时版本检查组件组装、程序版本和校验和。该流程无发布权限，后续推送会取消同分支尚未完成的旧验证。

## 正式发布

**无论选择哪种测试方式，正式服务端构建、签名与 GitHub Release 发布都在同一发布工作流中完成。** 按[维护者发布流程](./deployment.md#维护者发布)准备新版本。不得发布本地开发产物。CI 和 CPR 验证不发布、不部署。

1. 在已与远端同步的 `main` 上核对变更和更新日志。用相同选项依次执行 `scripts/publish --check <tag>` 和 `scripts/publish <tag>`，由脚本原子推送发布提交与新标签。
2. [Release (Linux amd64)](../../.github/workflows/release.yml) 并行构建平台前端、客户前端、Rust 网关和 TokenKit，同时准备 Go 依赖。组装任务下载同次运行中同一提交的平台前端、网关和原生库，校验下载摘要后静态链接。全部任务通过后，发布任务校验程序摘要，用它制作镜像、更新包和离线安装包。客户静态文件与代理示例单独打包。
3. 工作流完成校验和签名后默认直接发布。使用 `--stage` 时，先按维护者发布流程验收草稿。核对 GitHub Release、镜像摘要、签名和安装文件。失败时检查运行日志，不得移动已有标签或覆盖已发布的版本。

主分支的 Go 源码、构建规则或依赖清单变更后，[依赖预热](../../.github/workflows/release-parts.yml)会准备 Cargo 和 Go 缓存。标签可读取主分支缓存。无需等待预热完成即可发版，缓存未命中时会从源码构建。发布时始终根据目标提交重新生成前端和网关，并写入该版本的提交号、构建时间及更新验签公钥。

在发布工作流手动运行时留空标签和恢复摘要，可用临时版本检查同一编译路径，跳过密钥、签名和发布。按工作流创建到 `Assemble and verify Linux amd64` 步骤完成计时，另行核对客户前端完成时间和完整发布耗时。

组件在工作流内保留一天。如果组装前中断且组件已过期，确认目标版本尚未创建 Release 或草稿后，重新运行该标签的全部任务。已有草稿请按[维护者发布流程](./deployment.md#维护者发布)复核并继续发布。

## 查看发布结果

在仓库根目录执行以下命令，核对当前发布提交和工作流结果。将 `RUN_ID` 替换为查询到的运行编号。

```bash
gh run list --workflow release.yml --commit "$(git rev-parse HEAD)"
gh run watch RUN_ID --exit-status
```

在 Linux amd64 上下载并校验正式版二进制。请在空目录中执行以下命令，示例版本可替换为需要核对的标签。

```bash
tag=v1.0.0
gh release download "$tag" -R Victor-Tau/new-api -p "new-api-$tag" -p checksums-linux.txt &&
sha256sum --check checksums-linux.txt &&
chmod +x "new-api-$tag" &&
"./new-api-$tag" --version
```

输出应与标签一致。`checksums-linux.txt` 仅校验服务端二进制。安装器和 `new-api-customer-<tag>.tar.gz` 须另行核对同一 Release 的资产摘要。部署按[四服务安装](./deployment.md#四服务-docker-安装)执行，每个角色运行一个实例。

## 检查范围

| 工作流 | 检查或产物 |
| --- | --- |
| Release (Linux amd64) | 带签名的镜像和更新清单、二进制及校验和、Docker 安装包、客户静态包、Compose 配置和安装脚本 |
| CI 后端 | 根模块及两个独立 Go 模块的 vet、构建和测试，Rust 与 Go 计数对照 |
| CI 企业多租户 | 隔离验证站点和账务数据表、独立日志和 ClickHouse 投递。PostgreSQL 另验证分域空库初始化、拒绝旧库与服务恢复 |
| CI 前端 | 变更文件的 lint 和格式检查、Bun 类型检查、两套构建和分片执行的全量 Vitest 测试。前后端测试、静态检查和构建并行执行 |
| CI 传输验证 | 仅手动触发 CI 时运行，检查独立 CPR 网关、PostgreSQL 配置往返、HTTPS 代理、中转和并发取消 |
| [Verify Agent Notes](../../.github/workflows/verify-notes.yml) | 拉取请求或推送到 `main` 时校验笔记目录、格式、相对链接和归档封印。提交前按[文档规范](../../.agents/rules/documentation.md)运行 `make verify-notes` |
| [Build Electron App](../../.github/workflows/electron-build.yml) | 手动选择分支，下载 Windows 桌面开发安装包 |

## 使用开发镜像

准备 Docker Compose、OpenSSL 和回环端口 3000 至 3002。运行 `make dev-api-rebuild` 从 [Dockerfile.dev](../../Dockerfile.dev) 构建后端。已有 1.0.0 镜像也可先标记为 `new-api-dev:local`，再运行 `make dev-api`。首次运行会在 `~/.local/share/new-api-dev-v1` 创建[独立栈](../../scripts/domain-stack)，后续启动复用同一目录。可用 `DEV_STACK_DIR` 选择其他新目录。

开发镜像只嵌入占位页。调试管理页面时使用包含控制台的镜像。将 `https://admin.localhost/platform/` 代理至平台，将 `https://user.localhost` 和 `https://biz.localhost` 的接口分别代理至个人和企业服务，保留路径。为两个客户站提供 `web/customer-dist` 或客户开发服务器页面。首次创建时可用 `DEV_PLATFORM_ORIGIN`、`DEV_RETAIL_ORIGIN`、`DEV_ENTERPRISE_ORIGIN` 修改来源。检查 `/platform/api/status` 和 `/retail/api/site/bootstrap`。`make dev-web` 启动客户开发服务器，默认监听 `0.0.0.0:5173`，请限制访问来源。内置代理只覆盖部分 `/retail/` 接口。按[代理示例](../../deploy/customer-site.conf.example)将页面转至开发服务器，接口转至对应业务服务。

## 重置安装向导

`make reset-setup` 仅用于隔离的开发环境。它核对目录标记和[开发数据库标签](../../docker-compose.dev.yml)，清除平台库的安装记录、超级管理员及两项初始化设置后重启平台。对生产环境禁止执行。

## 企业站验证

[CI](../../.github/workflows/ci.yml) 在 PostgreSQL 9.6 和 16 上检验空库初始化、拒绝旧库、重复启动、独立日志、预留和权限。四进程测试还会验证相同编号的个人与企业用户日志、单站离线和配置重投。测试与生产的主库、独立日志库均为 PostgreSQL。外部日志投递测试单独使用 ClickHouse 作为接收端。矩阵中的旧表升级测试只覆盖模块行为，1.0.0 [拒绝接管旧库](./deployment.md#从旧版迁移)。

本地复核时，在专用 PostgreSQL 16 实例创建 `newapi_test`、`platform_test`、`retail_test`、`enterprise_test`、`organization_users_test`、`organization_logs_test` 六个空库。使用能在这些库中创建和清理 schema、创建和切换临时角色的测试账号。停止同实例其他测试，备好上文的非空嵌入页后，从仓库根目录运行以下命令。核对每个目标用例输出 `PASS`，跳过的用例不计入验证。

```bash
export TEST_POSTGRES_DSN='postgres://127.0.0.1:5432/newapi_test?sslmode=disable'
TEST_LOCAL_MATRIX=1 TEST_ORGANIZATION_DATABASES=1 go test -v -count=1 -run '^TestOrganizationUserDatabase$' ./model
TEST_DOMAIN_DATABASES=1 go test -v -count=1 -run '^TestDomainDatabase$' ./model
TEST_DOMAIN_DATABASES=1 go test -v -count=1 -run '^TestShared(RelaySite|Socket)Cutover$' ./router
export TEST_DOMAIN_BIN_DIR="$PWD/build/domain-commands"
go build -o "$TEST_DOMAIN_BIN_DIR/" ./cmd/...
go test -v -count=1 -run '^TestDomainProcesses$' ./internal/siteapp
```

复核[上一版升级](./deployment.md#从-v111-升级)时，在 v1.1.1 源码目录构建独立的 `go build -o /tmp/new-api-previous-init ./cmd/domain-init`，回到新版目录设置 `TEST_PREVIOUS_DOMAIN_INIT=/tmp/new-api-previous-init` 后再次运行 TestDomainProcesses 和 TestDemoBrowser。测试使用旧版建库并写入旧配置、派发记录和预留标记，再启动同一套新版进程。只用本地隔离测试库。

管理员可在平台顶栏打开「用户测试 Demo」。操作写入真实客户库，请只用测试账号。

- 「C 端（个人）」需要个人用户读取权限。点击后在新标签页打开[完整个人站](../../deploy/customer-site.conf.example)，原管理页面保留。个人站使用自身的登录状态。若浏览器已有个人会话，先核对账号，必要时退出并改用测试账号。模型、令牌、调试、日志、钱包和个人设置按站点开关和账号权限展示。密钥沿用个人站设置。若入口提示重试，检查个人站的 HTTPS 来源、已登记路径、平台到个人站的内部连接及客户静态包部署。
- 「B 端（企业）」需要企业目录读取权限。在管理页面填已登记的企业路径与测试账号。企业账号须有生效的合同与成员授权。测试密钥使用自动分组，额度为零，一小时后过期。切换企业前先退出测试账号。测试会话在访问令牌过期或平台重启时结束。

浏览器联调沿用上述隔离库与测试目录。将 `NODE_PATH` 设置为本机含 `playwright-core` 的 `node_modules` 目录，`TEST_CHROMIUM` 设置为 Chromium 可执行文件绝对路径。先在 `web/` 执行 `bun run build` 和 `bun run build:customer`，再在仓库根目录执行以下命令。测试通过两个独立的回环 HTTPS 来源加载内嵌控制台和 `web/customer-dist`，无需另起代理。

```bash
go build -o "$TEST_DOMAIN_BIN_DIR/" ./cmd/platform ./cmd/enterprise ./cmd/retail ./cmd/domain-init
TEST_DEMO_BROWSER=1 go test -v -count=1 -run '^TestDemoBrowser$' ./internal/siteapp
```
