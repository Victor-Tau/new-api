# Agent Note: 站点切换分别验证浏览器隔离和旧版恢复

Status: implemented

## Problem

同一浏览器可以同时打开个人站、平台和多家企业。单独修正首页路径仍会让刷新锁、下载和退出通知干扰别的站点。升级时，旧进程也可能在站点登记完成后重新接管数据库。

## Decision

[协同更新](./2026-12-31-stack-update.md)由平台专用本地接口提供状态。超级管理员可以在更新弹窗核对每个已登记私有网关的运行版本。断线只重查原任务，不重发安装。未接入的四服务实例需要先在宿主机接入或手动升级。

[站点入口](../../../../router/web-router.go)将[已登记的站点](./2026-12-29-site-boundaries.md)写入页面。[浏览器](../../../../web/src/lib/site.ts)以站点 ID 区分存储、刷新锁和通知，用规范化的根路径构造页面和请求地址。管理写入在二次验证前固定请求正文。[管理员初始密码](./2026-12-30-organization-accounts.md)和员工激活码只在交接时展示，账号本人在所属企业站设置自己的密码。

平台与个人站共用[侧栏和搜索](../../../../web/src/hooks/use-sidebar-view.ts)。平台忽略个人站的菜单偏好，按[企业权限](../../../../web/src/features/enterprise/lib/platform-navigation.ts)生成独立页面入口。[企业用户列表](./2026-12-30-organization-database.md)与企业账务共用企业选择控件，切换时重置成员分页。[平台请求日志](./2026-12-30-platform-request-logs.md)按权限读取两站用户的记录，审计日志另查授权。站点入口关闭了尾斜杠重定向，列表必须按注册路径请求，例如 `/platform/api/log/` 和 `/platform/api/task`。

[个人密钥](../../../../web/src/features/keys/api.ts)的列表、创建和更新请求使用 `/api/token/`，详情和单项删除使用 `/api/token/:id`。编号后多带一个斜杠会使删除请求无法匹配[已登记路由](../../../../router/api-router.go)。[确认删除用例](../../../../web/src/features/keys/components/__tests__/api-key-listing.test.tsx)核对请求路径，[浏览器联调](../../../../scripts/demo-browser.mjs)对照详情与删除地址，刷新后复核列表。

[平台根导航](../../../../web/src/hooks/use-sidebar-data.ts)依次展示数据日志、B端管理、C端管理、模型服务、平台管理和系统设置，隐藏没有获授权入口的栏目。请求日志任一来源的查看权限可打开系统架构。个人站的日志权限另控制分析看板和任务日志。平台的[头像菜单](../../../../web/src/components/profile-dropdown.tsx)保留安全与访问，避免菜单配置隐藏管理员绑定验证方式的入口。

[平台管理员目录](../../../../web/src/features/users/components/administrators.tsx)独立于个人用户列表。超级管理员按用户名和状态分页检索平台账号，授权与启停沿用一次性验证。账号恢复继续使用平台登录页的邮箱验证流程。[业务页](../../../../web/src/features/system-settings/billing/business-sections.tsx)按业务归属展示会员管理和两种定价。旧书签重定向到新路由，仍要求超级管理员。邀请返利管理沿用超级管理员权限、原配置和支付合规校验，入口归个人用户管理。业务页与系统设置共用配置读取、校验和保存逻辑，发布流程见[管理命令](./2026-12-30-management-commands.md)。

平台顶栏的[用户测试 Demo](./2026-12-31-user-demo.md)沿用管理员页面守卫。个人站在新标签页中使用自己的登录状态，企业测试会话由平台单独保管。

平台的公开站点配置没有运行版本，健康探针只返回服务状态。[在线更新](../../../../web/src/features/system-update/use-system-update.ts)和弹窗共用[管理员更新状态](../../../../controller/system_update.go)的 `version`。顶栏提醒、维护页、最低版本判断和下载操作随同一份状态刷新。检查发布列表时同步刷新运行版本，只有打开弹窗才轮询进度。未托管时展示四服务手动升级说明。已托管但不可用时说明签名要求。读取失败时隐藏安装操作。

1.0.0 的[数据库矩阵](../../../../.github/workflows/ci.yml)验证[空库初始化](./2026-12-30-domain-migration.md)、错库拒绝与四进程隔离。以下升级验证只适用于 0.x 单网关。旧版发布程序只支持 PostgreSQL，因此另用 v0.5.5、v0.6.1 和 v0.7.1 的真实源码分别初始化 PostgreSQL。每个版本依次验证建库、升级、恢复旧程序和再次升级，每阶段连续启动两次。恢复时写入个人账号、Key 和任务，v0.6.1 还写入待激活员工，再次升级时核对归属。v0.7.1 另用独立日志库和企业用户库，拒绝就绪后由该版修改企业管理员密码并新增员工，核对再次升级后的有效资料。候选程序此时尚未接收请求，适用[就绪前恢复规则](./2026-12-28-update-rollback-policy.md)。

## Alternatives considered

- 让客户端根据首段路径推定站点可以减少页面注入。中文编码、保留路径和配置变化会产生两套站点判断。
- 只创建一份模拟旧表便于跨库重复运行，但无法验证旧版应用对迁移结果的实际读写行为。
- 顶栏只列管理员分组能腾出横向空间，但会漏掉常规分组的日志。原样套用个人站菜单又会引入平台无法访问的钱包、密钥和个人查询。
- 将管理员目录嵌在个人用户页能复用弹窗。这样会把两种独立权限下的操作放在同一入口。把定价只做成设置页快捷方式也会造成打开页面后侧栏跳回系统设置。
- 公开站点配置加版本字段可以沿用个人站的读取方式，但会扩大平台和企业的公开信息范围。只改弹窗文案能显示版本，下载判断仍会缺少比较依据。

## Consequences

企业管理页可以直接收藏，新增页面时同步更新服务端页面清单。独立的管理员、业务和测试页面使用 `/administrators`、`/billing` 和 `/demo`。平台没有个人日志切换入口，个人记录仍在个人站查看。

管理员首次打开平台时会多读一次更新状态。状态不可用时不能据公开配置或发布列表推断运行版本，下载操作须等状态恢复。

旧地址和已失效的会话需要切换。就绪后写入的企业记录超出旧版识别范围，保持禁止手动回退。测试和线上连接均只接受 PostgreSQL。

## Verification

[站点路径测试](../../../../router/site_test.go)检查页面清单及未知地址的拒绝。

[平台更新测试](../../../../web/src/features/system-update/__tests__/platform-version.test.tsx)覆盖缺少版本的公开配置、过期配置、管理员状态读取失败和重试后的下载判断。

[平台导航测试](../../../../web/src/components/layout/components/__tests__/platform-navigation.test.tsx)覆盖不同权限、折叠和窄屏选择。[日志接口测试](../../../../web/src/features/usage-logs/__tests__/access.test.ts)核对管理员与个人查询路径。[站点分发测试](../../../../router/site_test.go)检查企业管理页仅在平台可直接打开。

[业务页导航测试](../../../../web/src/features/system-settings/billing/__tests__/navigation.test.tsx)检查旧地址跳转、无权直达和面包屑。[管理员目录测试](../../../../controller/user_manage_test.go)的 TestPlatformAdministratorDirectory 核对角色、筛选与分页总数。授权仍遵守 [OWASP 逐请求校验原则](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)。

[站点会话测试](../../../../web/src/lib/__tests__/site-session.test.ts)覆盖同源站点消息隔离。[企业工作台测试](../../../../web/src/features/enterprise/__tests__/site-management.test.tsx)检查请求内容绑定和激活。[表结构测试](../../../../model/site_test.go)核对重复迁移、独立日志、唯一性和旧数据。[旧发布版测试](../../../../model/site_release_test.go)仅供隔离环境复核 0.x 行为。真实浏览器和部署代理仍须在开通企业前联调。
