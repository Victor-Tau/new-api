# Agent Note: 开发机先验证，GitHub Actions 复核多库和发布

Status: implemented

## Problem

开发已迁到 16 核、32 GB 的专用服务器。每次编译或运行单测都要先推送分支，未获推送授权时连类型错误也无法在提交前确认。

## Decision

开发时按[本地验证步骤](../../../../docs/deployment/local-development.md#本地验证)检查 Go 各模块、Rust 和前端。[makefile](../../../../makefile) 允许在开发机运行测试、编译组件和启动开发服务。Linux 正式版的依赖预热和组装仍由 GitHub Actions 执行。

获授权推送后，按提交 SHA 核对 [CI](../../../../.github/workflows/ci.yml) 的多库结果。[发布工作流](../../../../.github/workflows/release.yml) 在同一次运行中构建、签名和发布正式版。开发机无需持有发布密钥。

## Alternatives considered

集中在托管运行器上执行所有检查，维护者只需维护一套工具链。代价是每轮调试都依赖推送权限和远程排队，即使只是验证一个独立模块。

## Consequences

开发者可以在提交前修复编译和单测错误，也要维护本地工具链与隔离测试库。本地单库结果无法覆盖 CI 的跨版本迁移、并发和独立日志库组合，验证记录须分开列出两者。

## Verification

在未设置 `GITHUB_ACTIONS` 的环境中，用临时 PostgreSQL 运行 `make test`，确认四个 Go 模块都执行测试。用 `make build-tokenkit-rust` 和 Go 对照测试核对原生库。执行 `make assemble-linux-amd64` 应在组装前被拒绝。
