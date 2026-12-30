# Agent Note: 站点切换分别验证浏览器隔离和旧版恢复

Status: implemented

## Problem

同一浏览器可以同时打开个人站、平台和多家企业。单独修正首页路径仍会让刷新锁、下载和退出通知干扰别的站点。升级时，旧进程也可能在站点登记完成后重新接管数据库。

## Decision

[站点入口](../../../../router/web-router.go)将[已登记的站点](./2026-12-29-site-boundaries.md)写入页面。[浏览器](../../../../web/src/lib/site.ts)以站点 ID 区分存储、刷新锁和通知，用规范化的根路径构造页面和请求地址。管理写入在二次验证前固定请求正文。[管理员初始密码](./2026-12-30-organization-accounts.md)和员工激活码只在交接时展示，账号本人在所属企业站设置自己的密码。

平台与个人站共用[侧栏和搜索](../../../../web/src/hooks/use-sidebar-view.ts)。平台忽略个人站的菜单偏好，按[企业权限](../../../../web/src/features/enterprise/lib/platform-navigation.ts)生成独立页面入口。[企业用户列表](./2026-12-30-organization-database.md)与企业账务共用企业选择控件，切换时重置成员分页。[平台请求日志](./2026-12-30-platform-request-logs.md)按权限读取两站用户的记录，审计日志另查授权。站点入口关闭了尾斜杠重定向，列表必须按注册路径请求，例如 `/platform/api/log/` 和 `/platform/api/task`。

平台的公开站点配置没有运行版本，健康探针只返回服务状态。[在线更新](../../../../web/src/features/system-update/use-system-update.ts)和弹窗共用[管理员更新状态](../../../../controller/system_update.go)的 `version`。顶栏提醒、维护页、最低版本判断和下载操作随同一份状态刷新。检查发布列表时同步刷新运行版本，只有打开弹窗才轮询进度。

1.0.0 的[数据库矩阵](../../../../.github/workflows/ci.yml)验证[空库初始化](./2026-12-30-domain-migration.md)、错库拒绝与四进程隔离。以下升级验证只适用于 0.x 单网关。旧版发布程序只支持 PostgreSQL，因此另用 v0.5.5、v0.6.1 和 v0.7.1 的真实源码分别初始化 PostgreSQL。每个版本依次验证建库、升级、恢复旧程序和再次升级，每阶段连续启动两次。恢复时写入个人账号、Key 和任务，v0.6.1 还写入待激活员工，再次升级时核对归属。v0.7.1 另用独立日志库和企业用户库，拒绝就绪后由该版修改企业管理员密码并新增员工，核对再次升级后的有效资料。候选程序此时尚未接收请求，适用[就绪前恢复规则](./2026-12-28-update-rollback-policy.md)。

## Alternatives considered

- 让客户端根据首段路径推定站点可以减少页面注入。中文编码、保留路径和配置变化会产生两套站点判断。
- 只创建一份模拟旧表便于跨库重复运行，但无法验证旧版应用对迁移结果的实际读写行为。
- 顶栏只列管理员分组能腾出横向空间，但会漏掉常规分组的日志。原样套用个人站菜单又会引入平台无法访问的钱包、密钥和个人查询。
- 公开站点配置加版本字段可以沿用个人站的读取方式，但会扩大平台和企业的公开信息范围。只改弹窗文案能显示版本，下载判断仍会缺少比较依据。

## Consequences

企业管理页可以直接收藏，新增页面时须同时更新服务端页面清单。平台没有个人日志切换入口，个人记录仍在个人站查看。

管理员首次打开平台时会多读一次更新状态。状态不可用时不能据公开配置或发布列表推断运行版本，下载操作须等状态恢复。

旧地址和已失效的会话需要切换。就绪后写入的企业记录超出旧版识别范围，保持禁止手动回退。测试用 MySQL 和 SQLite 限于验证路径，线上连接只接受 PostgreSQL。

## Verification

[平台更新测试](../../../../web/src/features/system-update/__tests__/platform-version.test.tsx)覆盖缺少版本的公开配置、过期配置、管理员状态读取失败和重试后的下载判断。

[平台导航测试](../../../../web/src/components/layout/components/__tests__/platform-navigation.test.tsx)覆盖不同权限、折叠和窄屏选择。[日志接口测试](../../../../web/src/features/usage-logs/__tests__/access.test.ts)核对管理员与个人查询路径。[站点分发测试](../../../../router/site_test.go)检查企业管理页仅在平台可直接打开。

[站点会话测试](../../../../web/src/lib/__tests__/site-session.test.ts)覆盖同源站点消息隔离。[企业工作台测试](../../../../web/src/features/enterprise/__tests__/site-management.test.tsx)检查请求内容绑定和激活。[表结构测试](../../../../model/site_test.go)核对重复迁移、独立日志、唯一性和旧数据。[旧发布版测试](../../../../model/site_release_test.go)仅供隔离环境复核 0.x 行为。真实浏览器和部署代理仍须在开通企业前联调。
