# Agent Note: 开发机先验证，GitHub Actions 复核多库和发布

Status: implemented

## Problem

开发机有足够资源运行各模块的编译和单测。若每轮检查都依赖远端运行器，未获推送授权时连类型错误也无法在提交前确认。正式版还需要签名密钥和可复核的构建来源。

## Decision

开发时按[本地验证步骤](../../../../docs/deployment/local-development.md#本地验证)检查 Go 各模块、Rust 和前端。[makefile](../../../../makefile) 允许在开发机运行测试、编译组件和启动开发服务。Linux 正式版的依赖预热和组装仍由 GitHub Actions 执行。

[前端构建](../../../../web/rsbuild.config.ts)按部署位置分别生成两个目录。平台将 `web/dist` 嵌入程序，从站点前缀加载资源。个人与企业各自托管 `web/customer-dist`，资源相对本站根路径加载。客户开发服务器的内置代理只覆盖部分个人站接口，企业路径和来源隔离要通过实际的同源代理验证。

[邮件插图](../../../../web/email_assets.go)和[平台控制台](../../../../web/console.go)属于同一个 Go 包。即使测试只经服务层引用邮件，也需要匹配 `dist` 的嵌入文件。后端、多库、传输验证和[依赖预热](../../../../.github/workflows/release-parts.yml)各自从干净检出创建空的 `web/dist/index.html`。正式组装只接收同次工作流的真实前端产物，仍检查两个入口页非空。

获授权推送后，按提交 SHA 核对 [CI](../../../../.github/workflows/ci.yml) 的多库结果。[发布工作流](../../../../.github/workflows/release.yml) 在同一次运行中构建、签名和发布正式版。开发机无需持有发布密钥。

## Alternatives considered

- 集中在托管运行器上执行所有检查，维护者只需维护一套工具链。代价是每轮调试都依赖推送权限和远程排队，即使只是验证一个独立模块。
- 复用开发机上的二进制可省去一次构建，但无法从发布任务核对程序、客户前端和签名清单是否对应同一标签提交。

## Consequences

开发者可以在提交前修复编译和单测错误，也要维护本地工具链与隔离测试库。本地单库结果无法覆盖 CI 的 PostgreSQL 版本矩阵、独立日志和[分域空库初始化](../architecture/2026-12-30-domain-migration.md)，验证记录须分开列出两者。

## Verification

在未设置 `GITHUB_ACTIONS` 的环境中，执行 `make build-all-web`，核对两个目录的 `index.html` 均非空。仅验证后端时可使用嵌入占位页，不能据此判断实际页面可用。用隔离的 PostgreSQL 运行 `make test`，确认四个 Go 模块都执行测试。用 `make build-tokenkit-rust` 和 Go 对照测试核对原生库。执行 `make assemble-linux-amd64` 应在组装前被拒绝。
