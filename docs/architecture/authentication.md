# 用户鉴权与登录会话

面板鉴权采用短期 Access Token、HttpOnly Refresh Cookie 与服务端登录会话控制面的组合。面板请求无需 `New-Api-User` 请求头。

平台、个人和企业分别使用[独立的 HTTPS 来源](./enterprise-multi-tenancy.md#入口与客户端地址)。每次登录只签发当前站点的会话。平台管理员从 `/platform/` 登录，个人用户从 `/retail/` 登录，企业成员从开户时分配的专属路径登录。以下 `{site}` 代表已登记的一个路径段，例如 `retail` 或 `acme`。企业站不开放个人注册、第三方账号绑定或个人充值。

## 鉴权模型

- Access Token 是有效期 15 分钟的 JWT，只保存在浏览器内存中，通过 `Authorization: Bearer <token>` 发送。
- Refresh Token 是随机不透明值，有效期最长 30 天。Cookie 路径为 `/{site}/api/user/auth`，中文站点段使用 UTF-8 百分号编码。浏览器只通过 `HttpOnly`、`SameSite=Strict` Cookie 持有它；服务端仅保存 HMAC 摘要，并在每次刷新时轮换。
- `new_api_has_session=1` 是脚本可读的会话提示，路径为 `/{site}/`。它与 Refresh Cookie 同时设置、过期和清除，不含凭据，不参与服务端鉴权。
- 各业务库的 `user_sessions` 记录站点、企业、成员、设备、IP、登录方式、最后活跃时间、到期时间和撤销状态。服务从本域数据库校验会话与用户身份。
- 用户的密码、状态、角色或安全因子发生安全相关变化时，`auth_version` 会递增并使旧登录会话失效。订阅带来的分组升降级只刷新授权缓存，不会退出任何登录设备。
- 三个站点服务均禁用共享 Redis。设置 `REDIS_CONN_STRING` 会导致[启动检查](../../internal/siteapp/run.go)失败。

各站点服务独立配置高强度随机 `SESSION_SECRET`，用于派生 Access Token、Security Proof、Refresh Token 摘要和 AuthFlow 摘要的不同用途密钥。更换该值会使该服务签发的登录凭据、临时鉴权流程和 Security Proof 失效。

从 v1.1.0 起，个人站登录、会话刷新及 `GET /retail/api/user/self` 不返回 `role`。平台个人用户列表及详情也移除了该字段。个人账号统一按普通用户处理。创建、修改和搜索个人用户时请省略 `role`。升级时先[更换客户前端](../deployment/deployment.md#在线升级)，再启动同版四服务。

## 新密码要求

平台管理员、企业管理员、企业成员和个人用户设置新密码时，均需输入 8 至 128 个字符，包含字母和十进制数字，并且混用大小写字母或包含特殊字符。按 Unicode 码点计数，标点和符号均可作特殊字符。空白字符保留并计入长度，不算特殊字符。建议使用至少 15 个字符并启用两步验证。已有密码仍可登录。

个人站找回密码、平台开通企业时生成的随机密码均为 24 位，也符合[新密码要求](../../common/account_password.go)。请使用密码管理器保存密码，避免转发个人重置链接。

## 管理操作

平台只使用独立管理员账号。安装引导创建首位超级管理员。首次登录后，从右上角头像进入「安全与访问」，启用两步验证或注册 Passkey。[管理接口](../../middleware/auth.go)逐次检查管理员的状态、鉴权版本和已登记的安全因子。管理员未配置第二种验证方式时，管理请求返回 `403 SECURITY_ENROLLMENT_REQUIRED`。验证状态查询失败或与登录身份不一致时，仍返回 `403 SECURITY_METHOD_UNAVAILABLE`。

超级管理员在[管理员目录](../../router/admin.go)通过 `POST /platform/api/admin/administrators` 邀请管理员，通过 `PATCH /platform/api/admin/administrators/:id` 修改状态和授权。两者都要提交完整权限矩阵，更新还要提交 `expected_version`。权限或状态调整使旧会话及待用恢复链接失效。个人客户不能通过角色变更成为平台管理员。

受邀者通过邮件链接设置密码。管理员忘记密码时可通过 `GET /platform/api/admin/administrators/recovery` 申请邮件，再向同一路径发送 `POST` 提交凭据和新密码。[一次性恢复链接](../../model/administrator.go)默认有效 10 分钟，绑定平台站点、账号安全版本和邮箱。密码重置保留现有 2FA 和 Passkey。

[企业管理接口](../../router/organization.go)只接受对应站点的授权浏览器会话。平台管理权限与企业成员权限分开授予。企业管理员可以授权本企业普通员工，自己的限额和模型组由平台调整。用户名和邮箱按站点确定查找范围，个人找回密码只处理个人账号。平台管理客户时经[内部命令](../../internal/management/management.go)在原站执行，客户站不接收管理员的浏览器会话。上游密钥仅在执行端配置，平台没有[读取渠道明文密钥的路由](../../router/channel-router.go)。

[开通企业或更换管理员](./enterprise-multi-tenancy.md#3-开户管理与停用)时，平台管理员设置有效期为 24 小时的初始密码。企业管理员在企业站提交初始密码后，`POST /{site}/api/user/login` 仅返回 `data.activation_token`，不签发会话。前端将此凭据和新密码提交到 `POST /{site}/api/organization/activate`。凭据最长有效 15 分钟，且不超过初始密码有效期。改密成功后须使用新密码重新登录。

普通员工在企业登录页通过[激活或自注册](./enterprise-multi-tenancy.md#3-开户管理与停用)加入。预建账号的专属码只允许设置该账号的密码。企业激活码可选单次或多次，每次仅创建一个新用户名。仅当企业管理员开启自注册时，员工才可不凭激活码注册。所有方式都需要在创建或激活后重新登录。

[发票接口](../guides/api-endpoints.md#电子发票)只允许使用控制台登录会话。申请、撤回、下载和确认均限定为操作人本人。平台按个人账务的读取和写入权限分别授权，附件下载始终按申请人校验。

风险审计和远程 Rust 网关管理只接受超级管理员的浏览器登录会话。个人访问令牌不能读取或修改这两类数据。网关管理的所有变更通过 `cpr.gateway` 一次性验证，绑定操作、SSH 别名、替换别名和待部署的包摘要。详见[远程 Rust 网关](../deployment/deployment.md#远程-rust-网关)。

中转层的[入站会话 ID](../guides/api-endpoints.md#请求与会话标识)由 API 客户端提供，仅用于关联日志和执行该用户的风险规则。它不能证明用户身份。登录会话的密钥和 Cookie 不参与入站会话 ID 采集。

管理员可在浏览器会话中查看版本和更新状态，是否支持更新以当前部署返回的状态为准。只有超级管理员可以执行已开放的更新操作。`system.update` 的一次性验证凭据绑定会话、操作和目标版本。为兼容原有验证流程，`channel` 字段固定为 `stable`。下载、重启、回退分别验证，个人访问令牌无法调用这些接口。

## 浏览器接口

密码登录使用 `POST /{site}/api/user/login`。个人站还支持已启用的 OAuth（含 Telegram）和微信登录。完成首步登录后，若响应中的 `data.require_verification` 为 `true`，客户端按 `methods` 选择可用方式，在五分钟内使用 `flow_token` 完成验证。此时尚未签发登录会话。

- 验证码走 `POST /{site}/api/user/login/verify`。
- 选择 Passkey 完成追加验证时，依次调用 `POST /{site}/api/user/login/passkey/begin` 和 `POST /{site}/api/user/login/passkey/finish`。直接使用 Passkey 登录走 `/{site}/api/user/passkey/login/` 下的 `begin` 和 `finish`，无需再输入 2FA 码。

登录完成后，客户端收到以下结构的响应。

```json
{
  "success": true,
  "data": {
    "access_token": "...",
    "token_type": "Bearer",
    "access_expires_at": 1730000000,
    "user": {},
    "session": {
      "sid": "...",
      "current": true,
      "login_method": "password",
      "ip": "...",
      "user_agent": "...",
      "created_at": 1730000000,
      "last_active_at": 1730000000,
      "expires_at": 1732592000
    }
  }
}
```

会话相关接口：

| 接口 | 鉴权 | 用途 |
| --- | --- | --- |
| `POST /{site}/api/user/auth/refresh` | Refresh Cookie 和 Origin 校验 | 轮换 Refresh Token 并签发新的 Access Token |
| `POST /{site}/api/user/auth/logout` | Refresh Cookie 和 Origin 校验，可同时携带 Bearer | 撤销当前登录会话并清除 Cookie |
| `GET /{site}/api/user/sessions` | Bearer | 查看当前站点、当前鉴权版本的有效登录会话，当前会话优先，最多 100 条 |
| `DELETE /{site}/api/user/sessions/:sid` | Bearer | 撤销指定登录会话，包括当前会话 |
| `POST /{site}/api/user/sessions/revoke-others` | Bearer | 保留当前会话并撤销当前站点的其他会话 |

客户端内存中已有会话时，应在 refresh/logout 请求中发送 `X-Auth-Session: <sid>`。Refresh Cookie 与该 SID 不一致时，两个端点都返回 `409 AUTH_SESSION_MISMATCH`，且不会轮换、撤销或清除任何会话；客户端先通过 refresh 清除本标签页的旧 SID、恢复 Cookie 当前对应的会话，再重试 logout。冷启动尚无内存会话时可以省略该请求头。

并发使用同一个 Refresh Token 时，服务端通过确定性轮换恢复同一个后继 Token，多个浏览器标签页不会因丢失“胜者”响应而被迫退出。最近一代 Refresh Token 在短暂容错窗口结束后再次出现会撤销对应会话；无法识别的更早代或随机 Token 只会被拒绝，不会允许攻击者凭猜测踢掉会话。

前端按站点 ID 区分本地存储键、刷新锁和通知通道，使用 Web Locks 串行化同一浏览器配置文件中同一站点的刷新，并通过 BroadcastChannel（不支持时回退到 `storage` 事件）仅同步会话标识和登录/退出事件；Access Token 与 Refresh Token 都不会通过跨标签页消息传递或持久化到 Web Storage。

前端将冷启动状态与登录状态分开管理。网络或服务端临时故障允许后续导航重试 refresh；服务端确认 Refresh Cookie 无效时才进入已完成的匿名状态。内存 SID 与 Cookie SID 不一致时，客户端清除旧内存身份并在不携带旧 SID 的情况下重试一次。

公开页冷启动时，若内存中没有身份且缺少会话提示，前端会跳过 refresh，避免匿名访问消耗 IP 限流额度。需要根据身份跳转的路由仍会主动刷新。提示缺失但 Refresh Cookie 有效的用户可在进入受保护页面时恢复会话。

## Session 签发限额与保留策略

签发 Session 时，服务端检查两项账户限制。

- `USER_SESSION_ACTIVE_LIMIT`（默认 `50`）：单用户未过期且状态为 active 的 Session 上限。达到上限时新登录返回 `409 AUTH_SESSION_LIMIT`。
- `USER_SESSION_ISSUANCE_LIMIT`（默认 `100`）和 `USER_SESSION_ISSUANCE_WINDOW_SECONDS`（默认 `86400`）：统计窗口内该用户创建的所有 Session，包含已撤销和旧鉴权版本的记录。达到上限时返回 `429 AUTH_SESSION_ISSUANCE_LIMIT`。

[直接签发](../../service/auth_session.go)在插入前分别计数，并发时可能少量超额。[完成登录挑战](../../model/login_verification.go)则在同一事务内锁定用户行、核对验证状态、检查两项上限并写入会话。两条路径在计数失败时都拒绝签发。

调低上限时已经超过活跃上限的账户不会被自动下线或挤掉旧会话；限制只作用于后续的新 Session 签发。

`USER_SESSION_REVOKED_RETENTION_DAYS`（默认 `7`）控制 revoked 行的审计保留期。签发计数依赖窗口内的行仍存在，因此签发窗口不得超过 revoked 保留期。如果配置超出，启动时会记录告警并将实际窗口钳制到保留期，避免提前删除 revoked 行导致限流计数被低估。

定时清理即使发现 `expires_at` 已过期，也不会删除 `created_at` 仍落在实际签发窗口内的行；尚未达到 revoked 保留期的撤销记录同样会继续保留。这样在扩大配置窗口时，过期清理不会静默削弱签发计数或审计保留。

活跃数量会计入状态仍为 active 但 `user_auth_version` 已过期的异常残留行，而设备列表只展示当前鉴权版本。因此遇到 `AUTH_SESSION_LIMIT` 时，应优先在仍已登录的设备上执行“撤销其他会话”，该操作会同时清理不可见的旧版本 active 行；没有可用设备时可使用密码重置撤销所有会话。密码重置不会清空签发窗口计数。

服务每小时分批删除过期 Session 和超过保留期的 revoked Session。`USER_SESSION_HOURLY_ALERT_THRESHOLD`（默认 `5000`）只在最近一小时全局签发量异常时记录告警，不会形成可被滥用的全站登录拒绝开关。

## Refresh/Logout 的 Origin 校验

平台、个人、企业三个服务都要求 `SESSION_COOKIE_SECURE=true`，各自只配置一个 `SESSION_COOKIE_TRUSTED_URL`。使用该服务对应前端的精确 HTTPS 来源，例如 `https://admin.example.com` 或 `https://admin.example.com:8443`。地址不能包含路径、查询参数、用户信息或通配符。企业专属路径不属于来源，企业站共用企业前端的来源。

`POST /{site}/api/user/auth/refresh`、`POST /{site}/api/user/auth/logout` 以及受 [SessionCookieOriginGuard](../../middleware/auth_origin.go) 保护的写入接口校验浏览器的 `Origin`。缺少此头时只接受单个合法 `Referer` 提供的来源。来源必须与当前服务的配置匹配，否则返回 `403 AUTH_ORIGIN_FORBIDDEN`。请求自身的 Host 和 `X-Forwarded-Proto` 不会自动获得信任。反向代理需保留浏览器的来源信息。

平台服务的配置示例

```env
SESSION_SECRET=<平台专用的高强度随机值>
SESSION_COOKIE_SECURE=true
SESSION_COOKIE_TRUSTED_URL=https://admin.example.com
```

个人和企业服务分别使用自己的密钥和来源。Cookie 写入接口的来源限制不替代模型接口的 CORS 策略。

## 可信代理与 IP 限流

Gin 默认会信任所有代理提供的客户端 IP 请求头。本项目改为兼顾常见反代拓扑和公网直连安全的三态配置：

- 未配置、空字符串或纯空白的 `TRUSTED_PROXIES` 默认信任 `127.0.0.0/8`、`::1`、`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16` 和 `fc00::/7`，并输出启动告警。该默认值覆盖同机 Nginx、Docker Compose 和常见内网反代；公网直连地址不在列表中，其伪造的 `X-Forwarded-For` 会被忽略。
- `TRUSTED_PROXIES=none`（大小写不敏感且必须单独使用）启用严格直连模式，不信任任何代理，`ClientIP()` 只使用 TCP 直连地址。
- 其他非空值按英文逗号解析为代理 IP/CIDR，并完全替代默认列表。应填写反向代理自身的地址而不是客户端网段；非法 CIDR、空列表或将 `none` 与其他值混用都会阻止服务启动。

Gin 只在请求的直连来源属于可信代理时解析客户端 IP 请求头，并从转发链右侧向左寻找首个非可信地址。因此常见 Nginx `$proxy_add_x_forwarded_for` 链中的公网客户端地址会阻止更左侧的伪造前缀生效。默认信任私网的残余风险是：能够从同一私网直接访问应用的其他机器或容器仍可伪造这些请求头；需要消除此风险时应使用 `none` 或配置精确代理地址。

分域运行时限流状态由各服务在进程内维护。各站分别限制请求，不共享 Redis 计数器。

开放注册时，建议同时启用 Turnstile 和邮箱验证。IP 限流只约束同一来源的请求。

## PAT 调用契约

面板 PAT（个人访问令牌）仅可在个人站使用，不能调用平台或企业管理接口。客户端通过 `Authorization: Bearer <pat>` 发送，也兼容单值 `Authorization: <pat>`。不接受 URL 参数，`New-Api-User` 不参与鉴权。

- 令牌格式为 `nap_` 加 43 位 base62 随机串（约 256 bit）。明文只在创建时返回一次，数据库只保存 SHA-256 摘要，该摘要同时作为审计记录中的 `token_ref`。
- 每个用户最多 20 个令牌，存放在 `user_access_tokens` 表。创建时必须选择 scope 和过期时间：默认 30 天，最短 1 小时，也允许永不过期（界面会提示风险）。过期令牌立即失效，超过保留期后由服务清理。
- scope 形如 `resource:action`，覆盖个人资料、API 令牌、用量、钱包和账户安全等个人功能。只能授予自己当前拥有的权限。个人站 PAT 不授予跨站管理权限。
- 每条面板路由都必须声明所需 scope。未声明的路由一律拒绝（403 `ACCESS_TOKEN_ROUTE_UNDECLARED`），scope 不足返回 403 `ACCESS_TOKEN_SCOPE_DENIED`，令牌过期返回 401 `ACCESS_TOKEN_EXPIRED`。
- PAT 不能创建、改名或撤销 PAT，也不能管理登录会话；这些接口只接受浏览器登录会话。
- 个人站 PAT 可在其授权范围内完成二次验证，Proof 绑定到该令牌。本人的密码、2FA、Passkey、账号绑定和注销需要 `account_security:write`。PAT 不能使用 OAuth 验证方式。
- 通过 PAT 完成的安全变更（如修改密码、2FA、Passkey）会让该用户的所有浏览器登录会话下线，令牌本身保持可用。
- 平台[停用或重新启用个人用户](../../model/management.go)时撤销其浏览器会话、删除 PAT 并停用模型 Key。重新启用账号不会恢复旧凭据。
- 最后使用时间和 IP 每个令牌每分钟最多更新一次；更新失败不影响请求。

## 临时鉴权流程与二次验证

OAuth 状态、登录挑战和 Passkey 验证等临时流程存放在 `auth_flows`。客户端持有随机 `flow_token`，数据库保存其 HMAC 摘要。服务端按站点和用途核对提供方、意图、用户或会话等约束，并原子消费流程。OAuth 登录流程还可携带邀请信息。

标准 OAuth 绑定弹窗通过同源 `postMessage` 把回调交给原窗口，由原窗口使用内存中的 Bearer 调用绑定接口。Telegram 使用[统一 OAuth 路由](../../router/api-router.go)，沿用已有账号绑定。[旧 Widget 登录与绑定入口](../../controller/telegram.go)返回 HTTP 410 和 `TELEGRAM_LEGACY_AUTH_REMOVED`，客户端需重新发起 OAuth。

敏感操作使用有效期 1 分钟、只能使用一次的 `X-Security-Proof`：

- `organization.manage` 仅向授权浏览器会话开放。平台管理员邀请和权限调整、配置发布、企业开户、管理员交接、模型组维护、成员授权、合同发布、充值、冲正和退款须使用 2FA 或 Passkey。Proof 绑定当前站点、企业、目标、操作及实际请求体摘要。变更内容或重试操作时须重新验证。
- `passkey.register`、`passkey.delete`：注册、删除 Passkey；
- `2fa.setup`、`2fa.disable`、`2fa.backup_codes.regenerate`：设置、关闭 2FA，重新生成备用码；
- `account.password.set`、`account.password.change`：首次设置、修改密码；
- `account.binding.bind`、`account.binding.unbind`：绑定、解绑邮箱或第三方账号；
- `account.delete`：注销账号，超级管理员不可用；
- `access_token.generate`、`access_token.update`、`access_token.revoke`：创建、修改、撤销 PAT，只能在浏览器登录会话中使用。

管理员对其他用户执行的高风险操作同样要求 Proof，且 scope 的 context 绑定被操作用户，签发给某个用户的 Proof 不能改用于另一个用户或另一种动作：

- `admin.user.delete`（`{"user_id"}`）：`DELETE /platform/api/user/:id` 与 `POST /platform/api/user/manage` 的 `delete`；
- `admin.user.manage`（`{"user_id","action"}`）用于 `POST /platform/api/user/manage` 的 `disable` 和 `enable`。请求体还须包含 `expected_version`、`reason` 和 `operation_id`。`add_quota` 另需个人账务写入权限，不要求此 Proof。
- `admin.user.update`（`{"user_id"}`）用于 `PUT /platform/api/user/` 修改客户密码。仅编辑显示名、分组、备注不要求此 Proof。客户接口拒绝 `admin_permissions`。
- `POST /platform/api/user/` 只创建普通个人用户，不接受管理员角色。
- `admin.user.referral`（`{"user_id"}`）：`PUT /platform/api/user/:id/referral`；
- `admin.user.passkey.reset`（`{"user_id"}`）：`DELETE /platform/api/user/:id/reset_passkey`；
- `admin.user.2fa.disable`（`{"user_id"}`）：`DELETE /platform/api/user/:id/2fa`；
- `admin.user.binding.clear`（`{"user_id","binding_type"}` 或 `{"user_id","provider_id"}`）：`DELETE /platform/api/user/:id/bindings/:binding_type` 与 `DELETE /platform/api/user/:id/oauth/bindings/:provider_id`。

这些 `admin.user.*` scope 只对管理员及以上角色签发。上述平台操作须使用平台浏览器会话。需要 Proof 时，管理员使用已启用的 2FA 或 Passkey 完成验证。

Proof 同时绑定用户、登录会话、用户鉴权版本、会话版本和 scope，不能跨用户、跨会话或跨用途复用。对 PAT 而言，Proof 绑定的“登录会话”就是令牌本身。

注册 Passkey 时，register begin 必须携带有效的 `passkey.register` Proof，首次注册也不例外。用户已启用 2FA 或已有 Passkey 时使用其中一种方式验证，否则使用密码；没有密码时使用已绑定的 OAuth。begin 会把授权结果保存到一次性 AuthFlow，finish 不再需要该请求头，只重新校验保存的授权。

## 1.0.0 客户端切换

1.0.0 只接受[全新数据库](../deployment/deployment.md#业务域分库)。原环境的登录会话、旧版 PAT、模型 Key 和未完成的验证流程不会转入新环境。请保留旧环境与备份，按[地址切换与回退](./enterprise-multi-tenancy.md#地址切换与回退)核对各站点的入口和回调地址。

新环境使用对应站点的账号登录。自建客户端按上述 AuthBundle、`flow_token` 和 Security Proof 契约接入。个人站在 `/retail/api/user/access_tokens` 管理 PAT。旧版 `users.access_token` 的过渡期不适用于新站点。
