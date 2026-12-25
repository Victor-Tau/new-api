# 本地开发

## 环境要求

| 工具 | 版本 |
| --- | --- |
| Go | 以 [`go.mod`](../../go.mod) 声明的版本为准 |
| Bun | CI 使用 1.4.4 |
| Docker | 仅使用容器化后端时需要 |

开发规范见 [AGENTS.md](../../AGENTS.md)，前端规范见 [web/AGENTS.md](../../web/AGENTS.md)。

## 使用容器化后端

适合只改前端。后端、PostgreSQL 和 Redis 在容器中运行：

```bash
make dev-api          # 启动后端，端口 3000
make dev-web          # 启动前端开发服务器，端口 5173
make dev-api-rebuild  # 修改 Go 代码后重建后端
```

`make dev` 依次执行前两步。打开 <http://localhost:5173>，`/api`、`/v1`、`/mj` 和 `/pg` 会代理到后端。后端不在 `http://localhost:3000` 时，设置 `VITE_REACT_APP_SERVER_URL`。

容器化后端由 [`Dockerfile.dev`](../../Dockerfile.dev) 构建，不包含控制台页面，访问 3000 端口只会看到占位页。

## 直接运行后端

根包通过 `//go:embed` 内嵌 `web/dist`，因此需要先构建一次前端：

```bash
cd web
bun install --frozen-lockfile
bun run build
cd ..
go run .
```

只开发后端时，也可以用占位文件代替前端构建：

```bash
mkdir -p web/dist && touch web/dist/index.html
```

直接执行 `go run .` 使用纯 Go 分词。容器化后端默认启用 [TokenKit 的 Rust 实现](../../tokenkit/README.md#rust-分词)。在 Linux amd64 主机上安装 Rust、Cargo、C 编译器及 libc 开发文件后，可执行 `make build-tokenkit-rust`，再用 `CGO_ENABLED=1 go run -tags tokenkit_rust .` 启动。

默认使用工作目录下的 SQLite 数据库 `one-api.db`。本地 HTTP 环境不要设置 `SESSION_COOKIE_SECURE=true`。

## 检查与测试

| 范围 | 命令 |
| --- | --- |
| 全部 Go 模块测试 | `make test` |
| 根模块静态检查 | `GOWORK=off go vet ./...` |
| 独立模块构建 | 在 `relaykit/`、`tokenkit/`、`pluginkit/` 中分别执行 `GOWORK=off go build ./...` |
| 前端类型检查 | `bun check -b`（在 `web/` 中） |
| 前端测试 | `bun run test`（在 `web/` 中） |
| 前端代码检查 | `bun run lint`（在 `web/` 中） |
| 前端翻译同步 | `bun run i18n:sync`（在 `web/` 中） |

涉及数据库行为的改动必须在 SQLite、MySQL 和 PostgreSQL 上实际验证，要求见 [AGENTS.md](../../AGENTS.md)。

## 重置安装向导

```bash
make reset-setup
```

该命令会删除开发数据库中的安装记录和超级管理员账号，不要对生产数据库执行。
