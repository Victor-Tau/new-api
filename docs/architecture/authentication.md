# 用户鉴权与登录会话

面板鉴权采用短期 Access Token、HttpOnly Refresh Cookie 与服务端登录会话控制面的组合。面板请求无需 `New-Api-User` 请求头。

每次登录只签发当前站点的会话。平台管理员从 `/platform/` 登录，个人用户从 `/retail/` 登录，企业成员从开户时分配的专属路径登录。以下 `{site}` 代表已登记的一个路径段，例如 `retail` 或 `acme`。企业站不开放个人注册、第三方账号绑定或个人充值。

## 鉴权模型

- Access Token 是有效期 15 分钟的 JWT，只保存在浏览器内存中，通过 `Authorization: Bearer <token>` 发送。
- Refresh Token 是随机不透明值，有效期最长 30 天。Cookie 路径为 `/{site}/api/user/auth`，中文站点段使用 UTF-8 百分号编码。浏览器只通过 `HttpOnly`、`SameSite=Strict` Cookie 持有它；服务端仅保存 HMAC 摘要，并在每次刷新时轮换。
- `new_api_has_session=1` 是脚本可读的会话提示，路径为 `/{site}/`。它与 Refresh Cookie 同时设置、过期和清除，不含凭据，不参与服务端鉴权。
- `user_sessions` 是登录会话控制面，记录站点、企业、成员、设备、IP、登录方式、最后活跃时间、到期时间和撤销状态。数据库中的 Session 状态是最终权威；缓存只用于加速读取。
- 用户的密码、状态、角色或安全因子发生安全相关变化时，`auth_version` 会递增并使旧登录会话失效。订阅带来的分组升降级只刷新授权缓存，不会退出任何登录设备。
- Redis 缓存保存用户鉴权快照和登录会话快照。版本栅栏和撤销 tombstone 防止旧缓存重新授权；Session 快照使用跟随 `SYNC_FREQUENCY` 的短 TTL，缓存未命中或未启用 Redis 时回退到数据库校验。

`SESSION_SECRET` 用于派生 Access Token、Security Proof、Refresh Token 摘要和 AuthFlow 摘要的不同用途密钥。生产环境必须配置高强度随机值；更换该值会使现有登录、临时鉴权流程和 Security Proof 全部失效。

## 管理操作

[企业管理接口](../../router/organization.go)只接受对应站点的授权浏览器会话。平台管理权限与企业成员权限分开授予。企业管理员可以授权本企业普通员工，自己的限额和模型组由平台调整。用户名和邮箱按站点确定查找范围，个人找回密码只处理个人账号。

[开通企业或更换管理员](./enterprise-multi-tenancy.md#3-开户管理与停用)时，平台管理员设置有效期为 24 小时的初始密码。企业管理员在企业站提交初始密码后，`POST /{site}/api/user/login` 仅返回 `data.activation_token`，不签发会话。前端将此凭据和新密码提交到 `POST /{site}/api/organization/activate`。凭据最长有效 15 分钟，且不超过初始密码有效期。改密成功后须使用新密码重新登录。

普通员工和升级前已取得有效激活码的管理员可在企业登录页输入一次性激活码并设置密码。激活使用同一接口，服务端核对企业、账号和成员状态。

[发票接口](../guides/api-endpoints.md#电子发票)只允许使用控制台登录会话。申请、撤回、下载和确认均限定为操作人本人。管理路由校验管理员角色，附件下载始终按申请人校验。

风险审计和远程 Rust 网关管理只接受超级管理员的浏览器登录会话。个人访问令牌不能读取或修改这两类数据。网关管理的所有变更通过 `cpr.gateway` 一次性验证，绑定操作、SSH 别名、替换别名和待部署的包摘要。详见[远程 Rust 网关](../deployment/deployment.md#远程-rust-网关)。

中转层的[入站会话 ID](../guides/api-endpoints.md#请求与会话标识)由 API 客户端提供，仅用于关联日志和执行该用户的风险规则。它不能证明用户身份。登录会话的密钥和 Cookie 不参与入站会话 ID 采集。

管理员可在浏览器会话中查看版本和更新状态，只有超级管理员可以执行更新操作。`system.update` 的一次性验证凭据绑定会话、操作和目标版本。为兼容原有验证流程，`channel` 字段固定为 `stable`。下载、重启、回退分别验证，个人访问令牌无法调用这些接口。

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
| `POST /{site}/api/user/auth/refresh` | Refresh Cookie；Secure 模式附加 Origin 校验 | 轮换 Refresh Token 并签发新的 Access Token |
| `POST /{site}/api/user/auth/logout` | Refresh Cookie；Secure 模式附加 Origin 校验，可同时携带 Bearer | 撤销当前登录会话并清除 Cookie |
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

升级时已经超过活跃上限的账户不会被自动下线或挤掉旧会话；限制只作用于后续的新 Session 签发。

`USER_SESSION_REVOKED_RETENTION_DAYS`（默认 `7`）控制 revoked 行的审计保留期。签发计数依赖窗口内的行仍存在，因此签发窗口不得超过 revoked 保留期。如果配置超出，启动时会记录告警并将实际窗口钳制到保留期，避免提前删除 revoked 行导致限流计数被低估。

定时清理即使发现 `expires_at` 已过期，也不会删除 `created_at` 仍落在实际签发窗口内的行；尚未达到 revoked 保留期的撤销记录同样会继续保留。这样在扩大配置窗口时，过期清理不会静默削弱签发计数或审计保留。

活跃数量会计入状态仍为 active 但 `user_auth_version` 已过期的异常残留行，而设备列表只展示当前鉴权版本。因此遇到 `AUTH_SESSION_LIMIT` 时，应优先在仍已登录的设备上执行“撤销其他会话”，该操作会同时清理不可见的旧版本 active 行；没有可用设备时可使用密码重置撤销所有会话。密码重置不会清空签发窗口计数。

服务每小时分批删除过期 Session 和超过保留期的 revoked Session。`USER_SESSION_HOURLY_ALERT_THRESHOLD`（默认 `5000`）只在最近一小时全局签发量异常时记录告警，不会形成可被滥用的全站登录拒绝开关。

## Refresh/Logout 的 Origin 校验

refresh/logout 的 Origin 防护与 Refresh Cookie 的 Secure 模式绑定：

- 未配置 `SESSION_COOKIE_SECURE` 或显式设为 `false` 时，Refresh Cookie 可用于本地 HTTP，refresh/logout 的 OriginGuard 关闭，并且不得配置 `SESSION_COOKIE_TRUSTED_URL`。这使 `http://localhost` 上不同端口的 Rsbuild/Vite 开发代理可以正常转发请求。该模式仅用于可信的本地开发环境，不应暴露到公网。
- `SESSION_COOKIE_SECURE=true` 时，Refresh Cookie 仅通过 HTTPS 发送，同时启用严格 OriginGuard。`POST /{site}/api/user/auth/refresh` 和 `POST /{site}/api/user/auth/logout` 会校验浏览器的 `Origin`；缺少 `Origin` 时只接受合法的单一 `Referer` 作为回退。允许来源包括请求自身的精确 Origin，以及 `SESSION_COOKIE_TRUSTED_URL` 中配置的精确 Origin。

Secure 模式的 Origin 校验不信任客户端直接发送的 `X-Forwarded-Proto`。TLS 在反向代理终止时，应将面板的公开 HTTPS Origin 明确写入 `SESSION_COOKIE_TRUSTED_URL`。

`SESSION_COOKIE_TRUSTED_URL` 列出刷新、退出以及受 `SessionCookieOriginGuard` 保护的企业写入接口信任的 Origin。站点前缀属于 URL 路径，不能填入这个配置项。

- 仅在 `SESSION_COOKIE_SECURE=true` 时配置；多个值用英文逗号分隔。
- 每项必须是精确的 HTTPS Origin，例如 `https://panel.example.com` 或 `https://panel.example.com:8443`。
- 不接受通配符、路径、查询参数、用户信息或域名后缀匹配。
- 不会修改 relay、旧 billing dashboard、`/retail/api/usage/token/` 或 `/retail/api/log/token` 的 CORS 行为。浏览器使用 `sk-` key 直连 relay 的场景保持不变。

本地 HTTP 开发示例（OriginGuard 关闭）：

```env
SESSION_SECRET=<local-random-value>
SESSION_COOKIE_SECURE=false
# SESSION_COOKIE_TRUSTED_URL 不得设置
```

生产 HTTPS 示例（OriginGuard 开启）：

```env
SESSION_SECRET=<high-entropy-random-value>
SESSION_COOKIE_SECURE=true
SESSION_COOKIE_TRUSTED_URL=https://panel.example.com,https://admin.example.com
```

## 可信代理与 IP 限流

Gin 默认会信任所有代理提供的客户端 IP 请求头。本项目改为兼顾常见反代拓扑和公网直连安全的三态配置：

- 未配置、空字符串或纯空白的 `TRUSTED_PROXIES` 默认信任 `127.0.0.0/8`、`::1`、`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16` 和 `fc00::/7`，并输出启动告警。该默认值覆盖同机 Nginx、Docker Compose 和常见内网反代；公网直连地址不在列表中，其伪造的 `X-Forwarded-For` 会被忽略。
- `TRUSTED_PROXIES=none`（大小写不敏感且必须单独使用）启用严格直连模式，不信任任何代理，`ClientIP()` 只使用 TCP 直连地址。
- 其他非空值按英文逗号解析为代理 IP/CIDR，并完全替代默认列表。应填写反向代理自身的地址而不是客户端网段；非法 CIDR、空列表或将 `none` 与其他值混用都会阻止服务启动。

Gin 只在请求的直连来源属于可信代理时解析客户端 IP 请求头，并从转发链右侧向左寻找首个非可信地址。因此常见 Nginx `$proxy_add_x_forwarded_for` 链中的公网客户端地址会阻止更左侧的伪造前缀生效。默认信任私网的残余风险是：能够从同一私网直接访问应用的其他机器或容器仍可伪造这些请求头；需要消除此风险时应使用 `none` 或配置精确代理地址。

Redis 通用限流使用 Lua 固定窗口，窗口交界处可能短时通过两倍配额。用户级模型成功请求限流使用 Redis List 近似滑动窗口，时间戳为 UTC。

开放注册时，建议同时启用 Turnstile 和邮箱验证。IP 限流只约束同一来源的请求。

## PAT 调用契约

面板 PAT（个人访问令牌）仅可在个人站使用。平台和企业站拒绝 PAT，即使令牌持有人是管理员或令牌包含管理权限。客户端通过 `Authorization: Bearer <pat>` 发送，也兼容单值 `Authorization: <pat>`；不接受 URL 参数。`New-Api-User` 不参与鉴权。

- 令牌格式为 `nap_` 加 43 位 base62 随机串（约 256 bit）。明文只在创建时返回一次，数据库只保存 SHA-256 摘要，该摘要同时作为审计记录中的 `token_ref`。
- 每个用户最多 20 个令牌，存放在 `user_access_tokens` 表。创建时必须选择 scope 和过期时间：默认 30 天，最短 1 小时，也允许永不过期（界面会提示风险）。过期令牌立即失效，超过保留期后由服务清理。
- scope 形如 `resource:action`。个人权限（资料、API 令牌、用量、钱包、账户安全）和部分后台权限由令牌目录定义；受 Casbin 保护的后台权限直接复用管理员权限矩阵的 resource 与 action。只能授予自己当前拥有的权限，并且每个请求都会重新读取角色和权限：撤回某项管理员权限后，携带该 scope 的令牌立即失去对应能力。
- 每条面板路由都必须声明所需 scope。未声明的路由一律拒绝（403 `ACCESS_TOKEN_ROUTE_UNDECLARED`），scope 不足返回 403 `ACCESS_TOKEN_SCOPE_DENIED`，令牌过期返回 401 `ACCESS_TOKEN_EXPIRED`。
- PAT 不能创建、改名或撤销 PAT，也不能管理登录会话；这些接口只接受浏览器登录会话。
- 个人站 PAT 可在其授权范围内完成二次验证，Proof 绑定到该令牌。本人的密码、2FA、Passkey、账号绑定和注销需要 `account_security:write`。PAT 不能使用 OAuth 验证方式。
- 通过 PAT 完成的安全变更（如修改密码、2FA、Passkey）会让该用户的所有浏览器登录会话下线，令牌本身保持可用。
- 用户被禁用期间，其令牌全部不可用，重新启用后恢复；注销或删除用户时，其令牌被删除。
- 最后使用时间和 IP 每个令牌每分钟最多更新一次；更新失败不影响请求。

## 临时鉴权流程与二次验证

OAuth 状态、登录挑战和 Passkey 验证等临时流程存放在 `auth_flows`。客户端持有随机 `flow_token`，数据库保存其 HMAC 摘要。服务端按站点和用途核对提供方、意图、用户或会话等约束，并原子消费流程。OAuth 登录流程还可携带邀请信息。

标准 OAuth 绑定弹窗通过同源 `postMessage` 把回调交给原窗口，由原窗口使用内存中的 Bearer 调用绑定接口。Telegram 使用[统一 OAuth 路由](../../router/api-router.go)，沿用已有账号绑定。[旧 Widget 登录与绑定入口](../../controller/telegram.go)返回 HTTP 410 和 `TELEGRAM_LEGACY_AUTH_REMOVED`，客户端需重新发起 OAuth。

敏感操作使用有效期 1 分钟、只能使用一次的 `X-Security-Proof`：

- `organization.manage` 仅向浏览器会话开放。企业开户、管理员交接、模型组维护、成员授权、合同发布、充值、冲正和退款须使用 2FA 或 Passkey。Proof 绑定当前站点、企业、目标、操作及实际请求体摘要。变更内容或重试操作时须重新验证。
- `channel.key.read`：查看渠道密钥；
- `passkey.register`、`passkey.delete`：注册、删除 Passkey；
- `2fa.setup`、`2fa.disable`、`2fa.backup_codes.regenerate`：设置、关闭 2FA，重新生成备用码；
- `account.password.set`、`account.password.change`：首次设置、修改密码；
- `account.binding.bind`、`account.binding.unbind`：绑定、解绑邮箱或第三方账号；
- `account.delete`：注销账号，超级管理员不可用；
- `access_token.generate`、`access_token.update`、`access_token.revoke`：创建、修改、撤销 PAT，只能在浏览器登录会话中使用。

管理员对其他用户执行的高风险操作同样要求 Proof，且 scope 的 context 绑定被操作用户，签发给某个用户的 Proof 不能改用于另一个用户或另一种动作：

- `admin.user.delete`（`{"user_id"}`）：`DELETE /platform/api/user/:id` 与 `POST /platform/api/user/manage` 的 `delete`；
- `admin.user.manage`（`{"user_id","action"}`，action 为 `disable` / `enable` / `promote` / `demote`）：`POST /platform/api/user/manage`；额度调整 `add_quota` 不要求 Proof；
- `admin.user.update`（`{"user_id"}`）：`PUT /platform/api/user/` 在请求包含新密码或 `admin_permissions` 时要求；仅修改显示名、分组、备注不要求；
- `admin.user.create`（`{"role"}`）：`POST /platform/api/user/` 创建管理员角色时要求；创建普通用户不要求；
- `admin.user.referral`（`{"user_id"}`）：`PUT /platform/api/user/:id/referral`；
- `admin.user.passkey.reset`（`{"user_id"}`）：`DELETE /platform/api/user/:id/reset_passkey`；
- `admin.user.2fa.disable`（`{"user_id"}`）：`DELETE /platform/api/user/:id/2fa`；
- `admin.user.binding.clear`（`{"user_id","binding_type"}` 或 `{"user_id","provider_id"}`）：`DELETE /platform/api/user/:id/bindings/:binding_type` 与 `DELETE /platform/api/user/:id/oauth/bindings/:provider_id`。

这些 `admin.user.*` scope 只对管理员及以上角色签发；已启用 2FA 或 Passkey 的管理员必须使用其中之一，未启用时回退到密码（或已绑定的 OAuth）重新认证；密码登录被关闭时不接受密码验证。上述平台操作必须使用平台浏览器会话。

Proof 同时绑定用户、登录会话、用户鉴权版本、会话版本和 scope，不能跨用户、跨会话或跨用途复用。对 PAT 而言，Proof 绑定的“登录会话”就是令牌本身。

注册 Passkey 时，register begin 必须携带有效的 `passkey.register` Proof，首次注册也不例外。用户已启用 2FA 或已有 Passkey 时使用其中一种方式验证，否则使用密码；没有密码时使用已绑定的 OAuth。begin 会把授权结果保存到一次性 AuthFlow，finish 不再需要该请求头，只重新校验保存的授权。

## 从旧认证机制迁移

- 首次升级到站点版本时，[迁移](../../model/site_binding.go)会撤销未绑定站点的登录会话，使未完成的旧验证流程失效。请从目标站点重新登录。原个人 Key 和任务归个人站。更新 OAuth 提供方登记的个人站回调后，再发起新的登录或绑定。

- 从 Gin session 迁移时，旧 `session` Cookie 失效，用户需要重新登录。
- 数据库迁移会新增 `user_sessions`、`auth_flows`、`external_identity_claims` 和 `users.auth_version`，并为已有用户初始化鉴权版本、回填 Telegram 账号唯一归属；若历史数据中同一 Telegram ID 已绑定多个用户，迁移会拒绝继续启动，需先消除歧义。
- 数据库迁移会为 Session 签发计数和分批清理新增索引；已有 `user_sessions` 很大时应为首次启动预留维护窗口。
- `user_sessions.previous_refresh_hash` 会从定长 `char(64)` 迁移为 `varchar(64)`。应用会兼容读取历史定长字段留下的空格填充；迁移后的目标结构必须保持幂等，连续启动不应反复执行列类型变更。
- 自建客户端应按新的 AuthBundle、`flow_token` 和 Security Proof 契约升级；PAT 客户端可直接移除 `New-Api-User`。
- 旧版 PAT 保留在 `users.access_token` 中，自新版首次启动起 30 天内照常可用，之后自动停用并返回 401 `ACCESS_TOKEN_LEGACY_RETIRED`。停用日期记录在 `options` 表的 `LegacyAccessTokenRetireAt`，由服务端写入，不能通过设置接口修改。过渡期内不能再生成旧版令牌，但可以撤销。
- 删除了 `/api/user/token*` 接口，改为 `/retail/api/user/access_tokens`。
- 不识别停用日期的旧版本会重新接受未撤销的旧版令牌，也无法核对企业归属。回退受[地址切换与回退](./enterprise-multi-tenancy.md#地址切换与回退)约束。
