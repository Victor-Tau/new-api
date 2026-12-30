# Agent Note: 登录挑战与登录会话在同一事务中提交

Status: implemented

## Problem

用户完成首步登录和追加验证之间，账号可能被停用，验证方式也可能改变。同一挑战还可能收到两个并发的完成请求。服务端既要防止重复创建会话，又要避免数据库拒绝插入时白白消耗登录授权。

## Decision

密码、OAuth 等入口通过 [setupLogin](../../../../controller/user.go) 检查已登记的验证方式。需要追加验证时，[StartLoginVerification](../../../../service/login_verification.go) 将首步登录方式和鉴权版本写入限时挑战。用户可以从可用的两步验证码和 Passkey 中选择一种。已完成用户验证的直接 Passkey 登录无需再走这次挑战。

[CreateUserSessionFromLoginFlow](../../../../model/login_verification.go) 把写入会话放在 [ConsumeAuthFlowWithAction](../../../../model/auth_flow.go) 的事务内。服务端锁定用户行，复查账号状态、鉴权版本、挑战内容和所选方法，核对签发限额。若需迁移旧 GitHub 绑定，相关写入也在这里提交。事务失败时挑战消费随之回滚。

[新密码校验](./2026-12-30-account-password.md)只约束新凭据。平台管理员首次登录后可用受限会话登记验证方式。[管理鉴权](../../../../middleware/auth.go)每次调用都核对管理员状态、角色及鉴权版本。只有核对通过且两步验证和 Passkey 均未登记，才返回 `403 SECURITY_ENROLLMENT_REQUIRED`。[查询失败提示](../../../../web/src/lib/query-client.ts)在同一次导航中只显示一次登记指引。状态查询失败或身份不一致仍返回 `403 SECURITY_METHOD_UNAVAILABLE`，避免引导已绑定的用户重设验证方式。两种拒绝均不放行管理请求。

## Alternatives considered

- 只在密码入口判断 2FA，改动集中，能继续使用原有验证码流程。但这条路径无法约束其他首步登录方式，也无法表达只登记 Passkey 的账号。可对照 `6f2333990` 对 `controller/user.go` 的修改。
- 先消费挑战，再复用普通会话签发函数，可以缩短事务并共用签发代码。但插入会话失败后，有效挑战也已用掉。该顺序见 `6f2333990` 的父提交中 [Verify2FALogin 所在文件](../../../../controller/twofa.go)。

## Consequences

同一挑战至多提交一个会话，用户状态和限额检查占用同一用户行锁。数据库事务只覆盖挑战和会话等数据库写入。[CompleteLoginVerification](../../../../service/login_verification.go) 在提交后签发令牌，若这一步失败则尝试撤销新会话，已经消费的挑战不会恢复。

[站点边界](./2026-12-29-site-boundaries.md)要求挑战和会话在同一站点内完成，错误站点不能核销挑战。

## Verification

[登录流程回归用例](../../../../controller/auth_flow_test.go)中，`TestSecurityLoginPasskeyConcurrentCompletionCreatesOneSession` 检查并发完成只产生一个会话，`TestSecurityLoginSessionFailureRollsBackChallengeConsumption` 检查插入失败时的回滚。[管理鉴权用例](../../../../middleware/auth_test.go)覆盖登记前后的访问及状态异常。[查询提示用例](../../../../web/src/lib/__tests__/server-error-notifications.test.ts)核对并发请求和再次导航。另查 `TestSecurityLoginRejectsChangedOrExpiredAuthorization` 和 `TestSecurityLoginPasskeyCannotCompleteAnotherChallenge`，分别核对授权变化、过期和挑战不匹配时的拒绝行为。
