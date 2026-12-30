# Agent Note: 各站点在设置新密码时执行相同的字符规则

Status: implemented

## Problem

个人注册、平台初始化和[企业管理员交接](./2026-12-30-organization-accounts.md)使用不同的密码要求。旧的个人找回流程从十六进制验证码截取新密码，不能满足 [ISS-003](../../../../docs/issues.md) 规定的组合。注册若等到保存时才发现密码不合格，会白白核销邮箱验证码。

## Decision

[账号密码](../../../../common/account_password.go)在生成哈希前统一校验。个人注册先校验新密码，再核销验证码。密码须为 8 至 128 个 Unicode 码点，含字母与十进制数字，并混用大小写字母或含标点、符号。空白按原样保留并计入长度。旧密码继续按原哈希核验，[登录挑战](./2026-09-06-login-challenge-transaction.md)和改密时的旧密码不受此规则影响。两步验证备用码沿用单独的处理路径。

[前端校验](../../../../web/src/lib/password-policy.ts)与强度提示共用字符分类。企业管理员初始密码和个人重置密码均将 18 个安全随机字节编码为 24 个 Base64 字符，重新抽取不合格的结果。浏览器随机源不可用时保留手工输入。密码登录关闭时，恢复流程仍拒绝请求。

## Alternatives considered

- 仅在各表单执行校验能快速反馈，但接口调用和后台生成密码会绕过约束。将规则放在账号写入边界能同时覆盖受邀者首次设置、激活、重置和改密。
- 只提高长度下限能保留不混用字符的长口令，符合 [OWASP 认证指南](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)的建议。项目明确要求八位混合口令可用，因此将十五位作为推荐长度。强制字符组合以及允许无第二因子的账号设置八位密码均与该指南存在差异。

## Consequences

旧账号不必集体改密。企业管理员初始密码的最短长度从 15 降至 8，所有新密码都受到组合约束。复杂度合格仍可能容易猜测。前端保留弱密码警告，平台管理接口继续强制登记第二因子。系统不重新编码原有哈希，临时 bcrypt 模式仍拒绝超过 72 字节的密码。

## Verification

[密码测试](../../../../controller/security_account_test.go)覆盖三种八位组合、缺少字母或数字、空白、Unicode、旧密码登录和改密后的会话失效。[邮箱测试](../../../../controller/email_delivery_test.go)验证不合格密码不消耗注册验证码、重置密码合规、过期与重放拒绝。[前端测试](../../../../web/src/components/__tests__/password-strength.test.tsx)比较提交校验和强度提示。依据为 [ASVS 5.0.0](https://asvs.owasp.org/) 第 6 至 8 章、[密码恢复指南](https://cheatsheetseries.owasp.org/cheatsheets/Forgot_Password_Cheat_Sheet.html)和[会话指南](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)。真实邮件交付及浏览器跨站流程需在部署环境联调。
