# Agent Note: 站点切换分别验证浏览器隔离和旧版恢复

Status: implemented

## Problem

同一浏览器可以同时打开个人站、平台和多家企业。单独修正首页路径仍会让刷新锁、下载和退出通知干扰别的站点。升级时，旧进程也可能在站点登记完成后重新接管数据库。

## Decision

[站点入口](../../../../router/web-router.go)将[已登记的站点](./2026-12-29-site-boundaries.md)写入页面。[浏览器](../../../../web/src/lib/site.ts)以站点 ID 区分存储、刷新锁和通知，用规范化的根路径构造页面和请求地址。管理写入在二次验证前固定请求正文。激活凭据只向本次操作的管理员显示，账号本人在所属企业站输入凭据和新密码。

[数据库矩阵](../../../../.github/workflows/ci.yml)在临时库中验证新表与旧字段升级。旧版发布程序只支持 PostgreSQL，因此另用 v0.5.5 的真实源码初始化 PostgreSQL。当前程序连续启动两次后，旧程序重新启动并写入个人账号、Key 和任务。此时尚未接收企业请求，适用[就绪前恢复规则](./2026-12-28-update-rollback-policy.md)。

## Alternatives considered

- 让客户端根据首段路径推定站点可以减少页面注入。中文编码、保留路径和配置变化会产生两套站点判断。
- 只创建一份模拟旧表便于跨库重复运行，但无法验证旧版应用对迁移结果的实际读写行为。

## Consequences

旧地址和已失效的会话需要切换。就绪后写入的企业记录超出旧版识别范围，保持禁止手动回退。测试用 MySQL 和 SQLite 限于验证路径，线上连接只接受 PostgreSQL。

## Verification

[站点会话测试](../../../../web/src/lib/__tests__/site-session.test.ts)覆盖同源站点消息隔离。[企业工作台测试](../../../../web/src/features/enterprise/__tests__/site-management.test.tsx)检查请求内容绑定和激活。[表结构测试](../../../../model/site_test.go)核对重复迁移、独立日志、唯一性和旧数据。[发布版测试](../../../../model/site_release_test.go)只在隔离的 PostgreSQL 工作流中执行。真实浏览器和部署代理仍须在开通企业前联调。
