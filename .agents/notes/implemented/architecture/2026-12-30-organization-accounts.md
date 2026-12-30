# Agent Note: 用户名按企业隔离，初始密码只用于首次改密

Status: implemented

## Problem

不同企业可能都用同一个管理员登录名，员工也可能用工作邮箱注册个人账号。全站查重会让企业开户因其他站点的账号返回 409。只放开重名时，按用户名读取第一条记录又可能选错登录账号，个人用户管理也可能改到企业成员。平台代设的密码若能持续用于登录，交接双方就会长期共享凭据。

## Decision

[企业用户分库](./2026-12-30-organization-database.md)接管账号存储和生效版本，保留这里的登录名范围、初始密码与交接规则。切换前的[用户表](../../../../model/user.go)以 `organization_id = 0` 标识个人及平台账号，企业账号保存非零企业 ID。该字段和 `account_type` 只在创建时写入。数据库按企业 ID 和用户名联合唯一。企业写入在新企业事务或已有企业行锁内校验用户名、规范化邮箱和邮箱形式的用户名，包含软删除账号。[成员查询](../../../../model/organization_members.go)同时核对用户和成员的企业 ID。1.0.0 的[独立业务库](./2026-12-30-domain-migration.md)分别保存个人和平台账号，企业身份与资料分别按企业业务库引用和专库版本读取。个人列表、搜索、总数、按 ID 管理和找回密码只处理个人范围，平台全站请求日志仍按原权限读取。

[站点边界](./2026-12-29-site-boundaries.md)确定密码登录的查找范围。用户名优先，邮箱兜底也在同一范围内。0.x 的[迁移](../../../../model/site_binding.go)在事务内替换全局唯一约束和导入库的等价单列唯一索引，核对复合索引定义。每次启动只按已有成员关系回填企业归属为零的账号，已有归属与成员冲突或缺少对应记录时拒绝启动。这样能覆盖[就绪前恢复](./2026-12-29-site-cutover.md)后旧程序新建的成员。

[开通与交接](../../../../controller/organization.go)要求平台管理会话、企业写权限和绑定请求正文的二次验证。[表单](../../../../web/src/features/enterprise/platform-organizations.tsx)可用浏览器安全随机源生成 24 位密码。服务端接受 15 至 128 个字符的非全空白初始密码，按登录加密配置接收，仅保存账号密码哈希。员工创建接口拒绝密码字段。企业管理员也是本企业成员，角色由企业的管理员成员 ID 确定。

新管理员处于待激活状态，账号禁用。初始密码只在创建后 24 小时内用于领取[一次性改密凭据](../../../../model/member_activation.go)，最长有效 15 分钟且不延长原有效期。改密时锁定企业、站点、成员和账号，复核现任管理员、状态、有效期及新旧密码差异，在同一事务中核销凭据、启用账号并记录审计。随后用新密码进入[常规登录](./2026-09-06-login-challenge-transaction.md)。换任时清除未激活旧管理员的初始密码，防止恢复为员工后继续使用。普通员工和已有的无密码待激活账号保留激活码流程。

## Alternatives considered

- 只按账号类型过滤列表可以保留全局唯一索引。但同名开户仍会失败，个人和各企业之间也会暴露用户名是否已占用。
- 只关联成员表查找企业用户可少存一个字段。但数据库无法直接约束每家企业内部的用户名唯一性，个人账号也需要反向查询才能确认归属。
- 为初始密码直接签发普通会话可以少登录一次。但操作人仍能使用相同凭据登录，前端改密提示也无法约束其他客户端。

## Consequences

个人和各企业独立管理同名账号。查询历史记录需同时指定来源域和用户 ID，企业资料还须核对企业 ID。允许同名写入后旧版无法恢复全局唯一性，禁止手动降级。初始密码丢失或过期时平台须更换管理员，不能取回原密码。企业登录依赖密码登录开关，关闭时拒绝开户和更换管理员。

## Verification

[账号测试](../../../../model/site_test.go)覆盖跨企业重名、企业内冲突、个人找回、过期、重放和升级索引。[管理接口测试](../../../../controller/user_manage_test.go)检查分页和按 ID 操作。[开户测试](../../../../controller/auth_session_test.go)检查加密要求和首次登录不发会话。[表单测试](../../../../web/src/features/enterprise/__tests__/platform.test.tsx)与[改密测试](../../../../web/src/features/enterprise/__tests__/site-management.test.tsx)核对交接、加密和失败重试。依据为 [OWASP ASVS 5.0.0](https://asvs.owasp.org/) 第 6 至 8 章、[认证指南](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)和[会话管理指南](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)。真实 PostgreSQL 版本、命令与结果以对应提交的 [CI](../../../../.github/workflows/ci.yml) 日志为准，浏览器交接和跨站改密仍需联调。

[94af117e1 的数据库验证](https://github.com/Victor-Tau/new-api/actions/runs/52663436944)在 PostgreSQL 9.6.24 和 16.16 上通过。CI 用 `go test -v -p 1 -parallel 2 -count=1 -run "^($suites)$" ./model` 检查新库、升级、独立日志、企业归属和首次改密，套件清单见[工作流](../../../../.github/workflows/ci.yml)。PostgreSQL 16.16 另用 `TEST_SITE_RELEASE_PHASE="$phase" go test -v -p 1 -parallel 2 -count=1 -run '^TestSiteReleaseUpgradePostgres$' ./model` 验证 v0.5.5 和 v0.6.1。建库、升级、恢复和再次升级各启动两次，旧进程写入的账号、Key、任务和 v0.6.1 员工归属均通过核对。
