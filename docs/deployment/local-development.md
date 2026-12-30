# 本地开发与持续集成

开发时优先在本地编译、检查类型和运行单元测试。获授权推送后，由 GitHub Actions 完成最终多库验证。正式发布须单独走[发布流程](#正式发布)。详见[仓库规则](../../AGENTS.md#本地开发与持续集成)、[前端规范](../../web/AGENTS.md#316-构建与部署)和[决策记录](../../.agents/notes/implemented/process/2026-12-30-local-development.md)。

## 本地验证

以下命令从仓库根目录执行，按改动范围选用。前端使用 Bun，笔记校验需要 Node.js 和 npx。Go 版本以各模块的 `go.mod` 为准。若系统 Go 较旧，可在根目录执行 `export GOTOOLCHAIN="$(go env GOVERSION)"`，让独立模块和 Cargo 调用的 Go 沿用根模块选定的工具链。

### 前端

```bash
(cd web && bun install --frozen-lockfile && bun check -b && bun run test)
```

与其他编译任务并行时，可在 `web/` 下用 `bun run test --maxWorkers=4` 限制并发。修改 TypeScript 或 TSX 后还要检查涉及文件的 lint 和格式。运行 `bun run dev` 启动 Rsbuild，或运行 `bun run build` 生成供 Go 嵌入的 `web/dist`。

### Go

根模块的 [main.go](../../main.go) 嵌入前端。运行完整网关前先执行 `make build-web`。仅检查后端时，可以像 CI 一样创建占位文件。

```bash
mkdir -p web/dist && touch web/dist/index.html
(
  set -e
  export GOWORK=off
  for module in . relaykit tokenkit pluginkit; do
    (cd "$module" && go vet ./... && go build ./...)
  done
)
```

独立模块可在各自目录运行 `GOWORK=off go test ./...`。运行四个模块的 `make test` 时，先准备仅供测试的 PostgreSQL 数据库，并用 `TEST_POSTGRES_DSN` 传入连接地址。[internal/testdb](../../internal/testdb/postgres.go) 要求地址为回环 IP、库名以 `_test` 结尾，测试账号须能创建和删除 schema。示例假定已创建 `newapi_test` 并配置好本机认证。

```bash
TEST_POSTGRES_DSN='postgres://127.0.0.1:5432/newapi_test?sslmode=disable' make test
```

涉及数据库行为的改动须在隔离的 PostgreSQL 实例上验证，覆盖日志共用主库和独立日志库两种配置。记录版本、命令和结果。CI 专用的多库和升级用例留给[企业站验证](#企业站验证)。

### Rust

使用支持 Rust 2024 的稳定工具链、C 编译器和 OpenSSL 命令行。在 Linux 上检查[独立网关](../../cpr-transfer/README.md)和 [TokenKit](../../tokenkit/README.md#rust-分词)。重建静态库后再运行 Go 对照测试。

```bash
(cd cpr-transfer && cargo test --locked)
(cd tokenkit/rust && cargo test --locked)
make build-tokenkit-rust
(cd tokenkit && CGO_ENABLED=1 GOWORK=off go test -tags tokenkit_rust -count=1 ./...)
```

### 文档

提交前运行 `make verify-notes`。改动锚点时运行 `make check-anchors`，检查源码指向笔记的引用。Markdown 文件路径和标题链接须另行核对。

## 推送后的验证

仅推送已获授权的分支。通过拉取请求触发 [CI](../../.github/workflows/ci.yml)，也可以在已推送的分支上手动运行。核对提交 SHA 和[各项结果](#检查范围)，分开记录本地和远程验证。未推送时明确标注 CI 未运行。

普通分支推送不会生成独立的服务端安装包。推送到 `codex/cpr-transfer` 会运行 [CPR 验证](../../.github/workflows/cpr.yml)，通过临时版本检查组件组装、程序版本和校验和。该流程无发布权限，后续推送会取消同分支尚未完成的旧验证。

## 正式发布

**正式服务端构建与 GitHub Release 发布必须在同一工作流中完成。** 按[维护者发布流程](./deployment.md#维护者发布)准备新版本。不得发布本地开发产物。CI 和 CPR 验证不发布、不部署。

1. 在已与远端同步的 `main` 上核对变更和更新日志。用相同选项依次执行 `scripts/publish --check <tag>` 和 `scripts/publish <tag>`，由脚本原子推送发布提交与新标签。
2. [Release (Linux amd64)](../../.github/workflows/release.yml) 并行准备前端、Rust 网关、更新策略检查及 TokenKit。全部通过后，工作流将同一次运行、同一提交的组件链接到一个程序，用它制作镜像、在线更新包和离线安装包。
3. 工作流完成校验和签名后默认直接发布。使用 `--stage` 时，先按维护者发布流程验收草稿。核对 GitHub Release、镜像摘要、签名和安装文件。失败时检查运行日志，不得移动已有标签或覆盖已发布的版本。

主分支的构建规则或依赖清单变更后，[依赖预热](../../.github/workflows/release-parts.yml)会准备 Bun、Cargo 和 Go 缓存。标签可读取主分支缓存。无需等待预热完成即可发版，缓存未命中时会从源码构建。发布时始终根据目标提交重新生成前端和网关，并写入该版本的提交号、构建时间及更新验签公钥。

组件在工作流内保留一天。如果组装前中断且组件已过期，确认目标版本尚未创建 Release 或草稿后，重新运行该标签的全部任务。已有草稿请按[维护者发布流程](./deployment.md#维护者发布)复核并继续发布。

## 查看发布结果

在仓库根目录执行以下命令，核对当前发布提交和工作流结果。将 `RUN_ID` 替换为查询到的运行编号。

```bash
gh run list --workflow release.yml --commit "$(git rev-parse HEAD)"
gh run watch RUN_ID --exit-status
```

在 Linux amd64 上下载并校验正式版二进制。请在空目录中执行以下命令，示例版本可替换为需要核对的标签。

```bash
tag=v0.5.5
gh release download "$tag" -R Victor-Tau/new-api -p "new-api-$tag" -p checksums-linux.txt &&
sha256sum --check checksums-linux.txt &&
chmod +x "new-api-$tag" &&
"./new-api-$tag" --version
```

输出应与标签一致。服务端只支持[单实例 Docker 部署](./deployment.md)。

## 检查范围

| 工作流 | 检查或产物 |
| --- | --- |
| Release (Linux amd64) | 带签名的镜像和更新清单、二进制及校验和、Docker 安装包、Compose 配置和安装脚本 |
| CI 后端 | 根模块及三个独立 Go 模块的 vet、构建和测试，Rust 与 Go 计数对照 |
| CI 企业多租户 | 隔离验证 SQLite、MySQL、PostgreSQL 的站点与账务迁移，核对独立日志和 ClickHouse 投递。生产主库与独立日志库仍使用 PostgreSQL |
| CI 前端 | 变更文件的 lint 和格式检查、Bun 类型检查和测试。前后端任务并行执行，每项任务最多使用两核 |
| CI 传输验证 | 仅手动触发 CI 时运行，检查独立 CPR 网关、PostgreSQL 配置往返、HTTPS 代理、中转和并发取消 |
| [Verify Agent Notes](../../.github/workflows/verify-notes.yml) | 拉取请求或推送到 `main` 时校验笔记目录、格式、相对链接和归档封印。提交前按[文档规范](../../.agents/rules/documentation.md)运行 `make verify-notes` |
| [Build Electron App](../../.github/workflows/electron-build.yml) | 手动选择分支，下载 Windows 桌面开发安装包 |

## 使用开发镜像

仅在隔离环境中运行，确保端口 3000 可用。前后端分开开发时，可用 `make dev-api-rebuild` 从 [Dockerfile.dev](../../Dockerfile.dev) 构建并启动后端，再用 `make dev-web` 启动前端。开发镜像仅嵌入占位页。

在 Linux amd64 上也可使用带完整控制台的已发布镜像。

```bash
docker pull ghcr.io/victor-tau/new-api:latest &&
docker tag ghcr.io/victor-tau/new-api:latest new-api-dev:local &&
make dev-api
```

也可以用 `docker load` 导入[发布镜像包](./deployment.md#docker)，将导入的版本标签重新标记为 `new-api-dev:local` 后运行 `make dev-api`。该命令使用 `--no-build`。[开发 Compose](../../docker-compose.dev.yml) 启动独立的 PostgreSQL 和 Redis，并为网关设置 `SQL_DSN`。单独启动预编译网关时必须提供 PostgreSQL 连接地址，见[数据库环境变量](./environment-variables.md#数据库)。

使用支持多站点的镜像时，从 `http://localhost:3000/platform/` 完成初始化，通过 `GET /platform/api/status` 检查网关。个人入口为 `http://localhost:3000/retail/`，默认 OpenAI Base URL 为 `http://localhost:3000/retail/v1`。开发代理和测试客户端也要保留完整站点前缀。首次迁移前按[部署指南](./deployment.md#从旧版迁移)核对镜像版本和数据库备份。

## 重置安装向导

仅限隔离的开发环境。在仓库根目录执行 `make reset-setup` 会检查正在运行的开发数据库容器名是否为 `new-api-dev-pg`，删除其中的安装记录、超级管理员账号以及 `SelfUseModeEnabled` 和 `DemoSiteEnabled` 两项设置，再重启开发网关。不要对生产数据库执行。

## 企业站验证

[CI](../../.github/workflows/ci.yml) 的 `tenant-databases` 在临时 SQLite、MySQL 5.7 和 8.4、PostgreSQL 9.6 和 16 上执行企业表新建、旧表升级、重复启动、独立日志、并发预留和权限测试。SQLite 任务另接独立 ClickHouse 服务，检查同一流水重投后只统计一次。生产主库和独立日志库仍使用 PostgreSQL。

PostgreSQL 16 任务还分别用 v0.5.5、v0.6.1 和 v0.7.1 源码初始化旧库，再用本次提交迁移。模拟候选进程尚未就绪时由旧版重启并写入个人数据。该验证不覆盖企业流量接入后的手动回退。测试地址只取工作流分配的临时服务端口，测试变量不要写入部署配置。
