# Agent Note: 先按路径确定站点，再核对会话和账号归属

Status: implemented

## Problem

1.0.0 的平台、个人和企业服务使用各自的 HTTPS 来源。多个企业仍共用企业域名。浏览器可以在同一来源下切换站点，SDK 也可以把同一把 Key 发往不同路径。前缀、登录账号、付款方三者若各自决定请求去向，错误的地址就可能选中另一个客户的业务。旧客户端还可能把协议名当成企业名。

## Decision

[登记表](../../../../model/site.go)按规范化后的 UTF-8 字节建立唯一约束。平台和个人站各有一个系统标识。企业开户在同一事务内登记路径、零余额钱包和待激活管理员。暂停仍保留路径，管理员交接同时停用旧账号。

[企业管理接口](../../../../controller/organization.go)用 HTTP 409 和稳定错误码区分路径冲突与账号冲突。[企业账号归属](./2026-12-30-organization-accounts.md)限定用户名和邮箱的查重范围。响应只说明需要检查的输入，不返回账号归属。[开通表单](../../../../web/src/features/enterprise/platform-organizations.tsx)在邮箱留空时标出用户名，填了邮箱时合并提示。修改后由管理员重新提交并确认。

[入口](../../../../router/site.go)在排空层内、Gin 匹配前按原始分段解码一次。只移除已登记的首段。路由匹配后按站点类型筛选模板，未知 API 不进入页面兜底。动态插件仅在个人站处理。[凭据检查](../../../../model/site_binding.go)再核对站点和账号，企业账号还要核对成员与企业状态。旧 Key 和任务归个人站的规则只适用于 0.x 切换。1.0.0 [从空库初始化](./2026-12-30-domain-migration.md)。

[登录挑战事务](./2026-09-06-login-challenge-transaction.md)将站点归属带入同一事务。刷新和注销在写入前检查所属站点。管理写入要求浏览器会话和绑定操作、目标、站点、请求内容的二次验证。认证依据见 [ASVS 5.0.0](https://asvs.owasp.org/) 第 6、7、8 章及 [OWASP 多租户指南](https://cheatsheetseries.owasp.org/cheatsheets/Multi_Tenant_Security_Cheat_Sheet.html)。

## Alternatives considered

- 为每家企业注册一棵路由树，便于单独挂载中间件。开户和暂停都需要同步运行中的路由表，旧协议路径判断也要逐个改动。
- 仅按 Cookie 路径隔离，浏览器可自动选择刷新凭据。同域脚本仍能访问其他路径，手动携带的请求头和 Key 也没有此限制。
- 空的 409 响应能隐藏已有账号信息，但操作人无法判断应修改站点路径还是管理员资料。分别提示用户名和邮箱则需要进一步区分[账号冲突检查](../../../../model/organization.go)合并查询的结果。

## Consequences

企业身份确定后，还需按[合同与模型组](./2026-12-29-contract-pricing.md)判断具体模型及价格。

新增企业不需要重启。每次请求多一次站点查询，授权需要回源，数据库不可用时拒绝请求。依赖旧路径的客户端和回调须先完成切换。企业数据写入后，旧程序无法识别归属，须遵守[升级回退约束](./2026-12-28-update-rollback-policy.md)。同域仍要求所有站点禁止执行租户提供的脚本。

## Verification

[开户接口测试](../../../../controller/auth_session_test.go)检查保留路径、重复路径、同企业账号冲突及初始密码校验失败时的回滚。[平台表单测试](../../../../web/src/features/enterprise/__tests__/platform.test.tsx)检查错误位置、输入保留和失败后不自动重试。

[入口回归](../../../../router/site_test.go)的 TestSiteDispatch 和 TestRetailLoginWalletSubscriptionAndInvoice 覆盖路径、个人余额、VIP、订阅和[开票预留](../feature/2026-12-29-invoice-reservations.md)。[开户回归](../../../../model/site_test.go)的 TestProvisionOrganizationConcurrentPathAndRollback 检查同路径竞争和失败回滚。[会话回归](../../../../controller/auth_session_test.go)的 TestSiteSessionCookieAndCredentialIsolation 检查跨站刷新、Cookie 路径和成员停用。见[站点切换验证](./2026-12-29-site-cutover.md)。

[独立服务入口](./2026-12-30-domain-services.md)沿用上述路径规则，并在匹配后检查运行进程的业务域。客户页面由外部前端提供。个人站保留动态插件入口。
