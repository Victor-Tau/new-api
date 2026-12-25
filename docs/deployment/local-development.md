# 开发与远程编译

**所有编译都先推送到 GitHub，再由 GitHub Actions 远程执行。** 规则适用于开发、测试、基准和发布。Go 各模块、Rust、前端、Docker 和 Electron 均在 GitHub 托管运行器上构建。详见[仓库规则](../../AGENTS.md#remote-builds-only-mandatory)和[前端规范](../../web/AGENTS.md#316-构建与部署)。

本地可以编辑文件、检查差异、校验文档链接、使用 Git 和运行已编译产物。禁止在开发机、服务器或本地容器中编译，包括会触发编译的测试、类型检查、开发服务器和容器重建。远程任务失败时查看日志，修复后重新推送。无法推送或运行 Actions 时保留未验证状态。

## 推送与验证

1. 确认要提交的文件，运行 `git diff --cached --check`，提交后将当前工作分支推送至 GitHub。
2. 每次分支推送都会触发 [Build (Linux amd64)](../../.github/workflows/build-linux-amd64.yml)。运行器依次构建前端、Rust 分词库和 Go 网关，再校验版本及 SHA-256。同一分支有更新时，旧构建会取消。
3. 在 Actions 中核对运行记录的提交 SHA 和结果。需要模块级检查时，选择 [CI](../../.github/workflows/ci.yml) 并在已推送的分支上点击 **Run workflow**。拉取请求也会触发 CI。

已安装并登录 GitHub CLI 时，可从仓库根目录查询当前提交。刚推送后若未列出运行记录，等待 GitHub 创建任务后再查询。

```bash
git push -u origin HEAD
gh run list --workflow build-linux-amd64.yml --commit "$(git rev-parse HEAD)"
```

将下方的 `RUN_ID` 替换为上一步列出的运行编号。在 Linux amd64 上可下载并校验当前提交的产物。

```bash
gh run watch RUN_ID --exit-status
sha=$(git rev-parse HEAD)
gh run download RUN_ID --name "new-api-linux-amd64-$sha" --dir "build/$sha"
cd "build/$sha/build"
sha256sum --check checksums-linux.txt
chmod +x "new-api-build-$sha"
"./new-api-build-$sha" --version
```

版本应为 `build-<完整提交 SHA>`。该开发产物内嵌前端和 [Rust TokenKit](../../tokenkit/README.md#rust-分词)，没有发布签名。正式部署使用[发布镜像](./deployment.md)，开发验证无需创建标签。

## 检查范围

| 工作流 | 检查或产物 |
| --- | --- |
| Build (Linux amd64) | 组合构建、版本、校验和及按提交 SHA 命名的开发产物 |
| CI 后端 | 根模块及三个独立 Go 模块的 vet、构建和测试，Rust 与 Go 计数对照 |
| CI 前端 | Bun 类型检查和测试 |
| [Build Electron App](../../.github/workflows/electron-build.yml) | 手动选择分支，下载 Windows 桌面开发安装包 |

专项测试、基准和其他编译步骤也应放在工作流中，先推送再验证。涉及数据库行为的改动仍须在真实 SQLite、MySQL 和 PostgreSQL 上验证，详见 [AGENTS.md](../../AGENTS.md)。

## 使用已有开发镜像

如需配合 PostgreSQL 和 Redis 调试，可用 `docker load` 导入已由 GitHub Actions 构建的镜像，确保本地镜像名为 `new-api-dev:local` 后运行 `make dev-api`。该命令使用 `--no-build`。常规分支构建提供 Linux 二进制，Docker 正式镜像和安装包由发布工作流提供。

## 重置安装向导

仅限隔离的开发环境。在仓库根目录执行 `make reset-setup` 会删除安装记录和超级管理员账号。不要对生产数据库执行。
