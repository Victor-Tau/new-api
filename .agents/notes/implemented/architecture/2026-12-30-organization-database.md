# Agent Note: 企业账号资料独立存储，主库事务决定生效版本

Status: implemented

## Problem

[按企业限定用户名](./2026-12-30-organization-accounts.md)允许不同站点使用同一登录名，但共用用户表时，个人业务只要漏掉筛选条件就会读到企业资料。把账号整体移到另一个数据库，又会拆开管理员首次改密、激活凭据核销和成员启用。旧密码失效和新成员生效需要同一个提交点。历史 Key、任务、会话、缓存和流水还要求全局用户 ID 保持不变。

## Decision

本节记录单网关的版本引用和配对规则。[业务域分库](./2026-12-30-domain-migration.md)沿用有效版本和配对，企业业务库改用独立主体序列，平台和个人身份由各自数据库持有。

在 0.x 单网关中，[企业用户库](../../../../model/organization_user.go)由 `ORG_SQL_DSN` 指定。所有企业共用本实例的专库，个人与平台账号留在主库 `users`。切换事务增加 `users_personal_only` 约束，防止新增写入路径把企业账号放回个人表。主库 `organization_principals` 与个人账号共用 [PostgreSQL 序列](https://www.postgresql.org/docs/9.6/functions-sequence.html)，保存全局 ID、归属、有效资料版本、角色、状态和鉴权版本。企业库的每个资料版本包含企业 ID、用户 ID、用户名、姓名、邮箱、密码哈希和设置。

[开户](../../../../model/organization.go)在新企业事务或企业行锁内核对所有已发布账号的登录名和邮箱，包括软删除记录。新资料写入独立库后，主库在同一事务中发布版本引用、成员关系和审计。[激活与停用](../../../../model/member_activation.go)同时更新身份状态、鉴权版本、凭据和成员记录。未提交或已替换的资料无法登录，也不占用登录名。版本缺失或归属不符时拒绝读取。资料库不可用时禁止改用个人库查找企业账号。

[平台用户列表](../../../../model/organization_members.go)要求平台管理会话和企业查看权限。服务端锁定一个企业，按成员 ID 分页，按该页的有效引用一次读取姓名和用户名。平台响应包含企业业务库内的用户 ID，企业站沿用成员 ID。两者均按当前管理员成员 ID 判断角色。

[站点授权](./2026-12-29-site-boundaries.md)仍按请求路径和凭据核验。个人和各企业可选中相同渠道和模型。[企业合同](./2026-12-29-contract-pricing.md)及[企业钱包和账本](./2026-12-29-organization-ledger.md)按企业独立保存，资金事务无需跨库提交。

## Alternatives considered

- 每家企业建一个库可以单独备份和恢复，但每次开户都要分配连接、管理凭据和单独迁移。一个专库可以沿用现有企业 ID 和站点授权。
- 用 [postgres_fdw](https://www.postgresql.org/docs/current/postgres-fdw.html) 关联账号表可以保留原有连接查询，但它不支持准备远端事务。分别修改远端密码与主库激活状态时，部分提交可能导致用户既不能登录也无法重试改密。
- 把企业钱包一起搬走便于按库分发账单，但会拆开任务终态、Key 限额和预留结算。现有企业流水已按企业和操作号唯一。

## Consequences

1.0.0 企业服务必须配置配对的资料库，平台与个人服务不得持有其凭据。不同业务域允许用户编号重复。

0.x 的[启动迁移](../../../../model/organization_user_migration.go)核对实际库名和配对标识。无企业成员的实例可只运行个人站。首次切换复制旧资料，保留原 ID，复核每份资料后在主库事务内替换账号。所有检查通过后才通知[启动进程](./2026-12-28-update-rollback-policy.md)就绪，确认失败回滚主库。确认后主库提交成功才开放流量。若进程在确认与提交之间退出，重启同版本时按主库已提交状态重新核对。禁止直接降级。

登录和用户列表会增加跨库查询。每次启动必须在单实例开放流量前清理没有任何有效或待切换引用的版本。改密前的哈希和失败事务中的孤立资料在此之前仍占用专库空间。两个库须停写后一并备份和恢复，见[运维步骤](../../../../docs/deployment/deployment.md#业务域分库)。

## Verification

[三库测试](../../../../model/organization_user_test.go)以 `TEST_ORGANIZATION_DATABASES=1 go test -v -p 1 -parallel 2 -count=1 -run '^TestOrganizationUserDatabase$' ./model` 覆盖独立库、序列、同名登录、首次改密、停用、错库、回滚、重启，以及同渠道同模型下的独立报价和分账。[发布版迁移测试](../../../../model/site_release_test.go)覆盖 v0.7.1 就绪拒绝、旧进程改密和再次升级。认证依据沿用[账号交接规范](./2026-12-30-organization-accounts.md)。

[提交 b93783b03 的 CI](https://github.com/Victor-Tau/new-api/actions/runs/52674653013) 在 [PostgreSQL 9.6.24](https://github.com/Victor-Tau/new-api/actions/runs/52674653013/job/163014050193) 和 [16.16](https://github.com/Victor-Tau/new-api/actions/runs/52674653013/job/163014050299) 上通过三库测试。16.16 另用 `TEST_SITE_RELEASE_PHASE="$phase" go test -v -p 1 -parallel 2 -count=1 -run '^TestSiteReleaseUpgradePostgres$' ./model` 验证 v0.5.5、v0.6.1 和 v0.7.1。建库、升级、恢复旧进程、再次升级四个阶段各启动两次，结果均通过。v0.7.1 恢复期间修改的密码、新成员、原管理员的 Key、任务、钱包及独立日志均通过核对。
