# Agent Note: 在原站执行管理操作

Status: implemented

## Problem

[分域运行](./2026-12-30-domain-services.md)后，平台服务的用户表只含独立管理员。管理员与客户的数字 ID 可能相同。若在平台本地执行充值、查询发票或编辑用户，就会读错对象。若把用户会话转给原站，又会混淆发起人和被管理者。

## Decision

[操作清单](../../../../controller/management.go)逐项指定所属服务、操作、过滤项、权限和执行函数。[入口](../../../../router/api-router.go)保留管理权限检查。平台核验登录、多因素验证状态和细分权限。删除账号、改密、撤销绑定、重置二次验证等操作沿用一次性凭证。客户账号不得调整为平台角色。平台管理员在独立目录中邀请、授权和恢复。

[内部接口](../../../../internal/management/endpoint.go)以相互认证的服务连接和短时授权绑定操作及内容。原站只分发已登记的处理函数，复核目标、权限和验证范围。每次调用重建参数，排除浏览器的凭据与网址。审核发票只取待处理统计。原站审计使用负数记录平台操作者，避免同号客户查询到管理员的操作。平台保存命令编号、来源域、操作者和结果，客户资料只在查询时返回。[架构图](../feature/2026-12-30-service-map.md)沿用此授权通道，每站只返回发往模型服务的次数。[跨站请求日志](./2026-12-30-platform-request-logs.md)按来源授权，导出每批重新检查。

[状态变更与企业命令](../../../../internal/management/management.go)的回执与业务变更在同一事务提交。已有支付、订阅等处理函数自行提交事务和刷新缓存。原站在这些函数执行前先持久化操作号及带密钥的内容摘要。收到同号命令时复核摘要，重复成功只返回执行结果，兑换码等一次性内容不会再次返回。回执尚未完成时返回冲突，需按请求号核对原站记录，禁止自动重做。

[设置](../../../../controller/management_options.go)中的个人支付、[零售定价、消费折扣及充值优惠](../feature/2026-12-31-retail-pricing.md)、邀请、会员和第三方登录在个人服务修改。邮箱、验证方式与显示单位可分别指定站点。模型价格和注册开关仍须发布版本。安全验证依据见 [OWASP ASVS 5.0.0](https://asvs.owasp.org/) 与 [会话管理指南](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)。

[个人用户权限与定价](../../../../controller/retail_access.go)按账号管理和计费写入分别授权。单次操作最多包含一百个用户，使用管理员会话和 `admin.user.access` 一次性验证，绑定全部目标、动作、选项、密钥编号及价格版本。平台和个人站分别复核。密钥列表仅返回编号、名称、状态和过期时间，启停前锁定所属用户及密钥。发布预览仅返回继承人数和待核对数量。

## Alternatives considered

- 直接代理管理路由可以节约接入工作，但新路由可能无意获得跨域访问权。限定命令和参数能逐项审查授权范围。
- 把原站处理函数放入一个外层事务可以简化回执。原处理函数自行使用全局连接并提交，外层事务无法保证其变更一起回滚，因此保留未确认状态。

## Consequences

独立管理员不能取得客户会话、密钥或钱包。客户服务离线时相关操作返回失败。新增管理操作需要明确登记和测试。原站提交后、回执完成前的进程中断需要人工核对。完整支付回调和真实邮件投递仍需在部署环境验证。

## Verification

[管理用例](../../../../controller/user_manage_test.go)和[分域用例](../../../../internal/management/management_test.go)通过测试证书和隔离的 PostgreSQL 库验证同号身份、越权、幂等调整、发票文件、账户验证与已发布配置保护。运行 `go test -count=1 ./controller ./internal/management -run '^Test(OwnedManagement|Management)$'`。

[验证用例](../../../../controller/admin_user_verification_test.go)用 TestRetailBatchProofIsSingleUseAndBoundToSelectedValues 核对改值和重放拒绝。TestOwnedManagement 覆盖跨站批量调整及密钥停用。
