# Agent Note: Docker 在线升级区分启动失败恢复与就绪后手动回退

Status: implemented

## Problem

Docker 镜像中的启动进程可以比应用旧多个版本。新版启动失败时，旧应用必须能接管已迁移的数据库。新版开始接收请求后，新增的数据和配置可能超出旧应用的读取能力。两次切换面对的兼容性要求不同。

## Decision

本文的进程切换和回退规则适用于原单容器更新器。[四服务协调器](./2026-12-31-stack-update.md)复用签名与版本下限，使用宿主机备份和整体就绪检查。平台禁止只替换本服务，协同更新不开放就绪后手动降级。

[发布脚本](../../../../scripts/publish)在第 1 版签名清单中保留 `rollback_safe: true`，兼容每次启动都检查该字段的旧进程。`minimum_version` 的下限和默认值均为 v1.0.0。[全新安装](./2026-12-30-domain-migration.md)要求新身份和独立空库，0.x 不在兼容范围。只有验证过兼容范围内的旧版能读取新版运行后写入的数据和配置，才通过 `--rollback-safe` 将 `manual_rollback_safe` 设为真。

在受更新进程管理的部署中，[站点入口](../../../../internal/siteapp/run.go)在核对数据库归属、绑定公开端口和检查数据库连通性后调用 `Ready`。[模型服务](../../../../internal/siteapp/relay.go)在加载配置、注册内部处理器后通知就绪。默认[四服务安装](../../../../docker-compose.yml)直接启动各角色，不经过此更新进程。候选进程在 `starting` 阶段退出或三分钟内未就绪时，[启动进程](../../../../internal/update/supervisor_linux.go)尝试恢复原应用。

就绪后，[refreshRollback](../../../../internal/update/runtime.go)每次读取状态都依据当前运行版本的签名清单重算权限。旧启动进程重写状态文件会丢弃新字段，待安装版本的声明也不能决定当前版本能否回退。[canRollBackTo](../../../../internal/update/release.go)仅在旧清单缺少新字段时沿用原回退声明。手动回退只允许切回同一主版本且不低于最低版本的上一运行版本，重启前还须校验旧程序。

## Alternatives considered

- 一个 `rollback_safe` 开关便于所有版本共用校验逻辑。但关闭手动回退会同时阻止旧进程安装并启动新版，即使启动失败时能恢复。
- 将最低版本默认设为上一发布版可缩小每次发布的兼容性验证范围。但客户端只提供最新正式版，跳过一个补丁就可能失去在线升级路径。

## Consequences

满足最低版本要求的实例可以跨补丁升级，禁用手动回退也不影响启动失败恢复。两种切换都不还原数据库，破坏性迁移必须分阶段执行。若运行环境或迁移要求更高的起始版本，发布时须显式提高最低版本。

## Verification

- `git show a553581ab -- scripts/publish` 可核对两项旧策略。[CPR 验证](../../../../.github/workflows/cpr.yml)将 [TestLegacyPublishedPolicy](../../../../internal/update/legacy_test.go) 放入 v0.5.0 源码，检查旧更新器能下载并校验默认禁止手动回退的发布包。
- [TestUpgradeDoesNotRequireManualRollback](../../../../internal/update/update_test.go) 覆盖跨版本升级、旧状态丢字段、拒绝回退时保留待安装版本，以及旧程序或当前签名损坏时不触发重启。实际迁移后的数据兼容性仍需单独验证。
