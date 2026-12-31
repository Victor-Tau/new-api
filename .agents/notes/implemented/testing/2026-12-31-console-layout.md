# Agent Note: 三站按路由核对页面层级和窄屏操作

Status: implemented

## Problem

平台和个人站共用页面框架，企业站有独立工作区。只看模型权限组会漏掉移动菜单、企业标签和设置表单。仅核对返回状态码也无法排除登录重定向、无权访问或模拟响应引起的错误页。

## Decision

[分区页](../../../../web/src/components/layout/components/section-page-layout.tsx)允许标题换行，主要操作在标题旁或下一行。平台与个人站[侧栏](../../../../web/src/components/layout/components/nav-group.tsx)标出当前页，个人站[移动菜单](../../../../web/src/components/layout/components/public-header.tsx)复用 Sheet 处理焦点和关闭。[企业工作区](../../../../web/src/features/enterprise/organization.tsx)把有权查看的标签换行排列。[模型权限组](../architecture/2026-12-31-model-permissions.md)和发布状态分开核对。

在 `web/` 运行以下检查。对照[路由目录](../../../../web/src/routes/)和各功能的分区注册表，将 `$section` 展开到具体页面。用平台超级管理员、个人用户、企业管理员三种身份进入对应页面，记录实际落点、标题、选中导航、可见操作和渲染错误。在 1280 × 900 和 375 × 768 比较正文、文字与控件边界，另用 375 × 780 触摸模式走关键操作。矩阵允许在表内滚动，开关透明触摸区可以伸入页边距。

```sh
bun check -b
bun run test src/features/enterprise/__tests__/platform.test.tsx src/features/enterprise/__tests__/organization.test.tsx src/components/layout/components/__tests__/platform-navigation.test.tsx src/features/system-settings/auth/__tests__/oauth-settings.test.tsx
bun run build
bun run build:customer
```

## Alternatives considered

- 组件测试方便反复核对键盘、焦点和角色授权。jsdom 缺少实际排版，六列供应商标签在手机上挤在一起时仍能按名称找到每一项。
- 路由总数容易核算，却无法区分空列表、错误页与访问拒绝。检查时一并记录最终正文和状态。

## Consequences

窄屏上的标题和标签能显示完整，代价是占用更多首屏高度。记录的路径只代表检查时的分区，新增分区后需重新核对。

## Verification

ISS-116 在本机 Chromium 使用两套前端构建与模拟接口，检查平台 73、个人站 34、企业站 6 个页面或路由。各行列出的路径共用同一检查结果。路径省略站点前缀。

| 站点和前缀 | 页面或子路径 | 两种宽度的结果 |
| --- | --- | --- |
| 平台 | sign-in、setup、security、system-info | 显示登录、初始化、安全设置和系统任务，标题及表单可见 |
| 平台 dashboard | models、flow、users、architecture | 面板标签与当前视图相符，分析和架构入口可达 |
| 平台 dashboard | organizations、organization-users、billing、pricing | 企业列表、成员、账单和合同矩阵各自显示标题及空态 |
| 平台 dashboard | model-groups | 核对超长组名、独立展开、矩阵搜索、进入编辑、新建校验、失败回执和发布确认，切回后保留展开状态 |
| 平台 | administrators、users、channels、cpr-gateways、invoice-management、redemption-codes、risk-audit、subscriptions | 列表、空态和管理操作可达 |
| 平台 models | vendors、metadata、deployments | 显示供应商、模型资料和部署操作 |
| 平台 usage-logs | common、drawing、task、audit | 请求、绘图、任务和审计的筛选或切换控件可见 |
| 平台 demo | retail、enterprise | 检查时分别显示对应的测试登录表单。ISS-117 改用[个人站新标签页](../architecture/2026-12-31-user-demo.md)，跳转和会话隔离按该项复验 |
| 平台 billing | model-pricing、retail-pricing、discounts、referral、topup-discounts、vip | 核对配置页标题和分组，价目、折扣两页显示各自的新增按钮 |
| 平台 system-settings/auth | basic-auth、oauth、passkey、bot-protection、custom-oauth | 作用范围和操作区分行，OAuth 窄屏分两行显示六个供应商，支持方向键切换 |
| 平台 system-settings/billing | quota、currency、payment、checkin | 额度、货币、支付和签到表单可见，货币设置的站点切换与保存分开排列 |
| 平台 system-settings/content | dashboard、announcements、api-info、faq、uptime-kuma、chat、drawing | 内容页新增或保存操作和配置区可见 |
| 平台 system-settings/models | global、gemini、claude、grok、model-deployment | 各模型设置与保存区可见 |
| 平台 system-settings/operations | behavior、alerts、email、worker、logs、performance、update-checker | 行为、告警、邮件、代理、日志、性能和维护页可加载，模拟版本不可用时显示未知版本 |
| 平台 system-settings/request-policies | routing、health | 路由和健康配置分开显示，表单和保存入口可达 |
| 平台 system-settings/security | rate-limit、ssrf、token-limits | 控制项和保存入口可见 |
| 平台 system-settings/site | system-info、notice、header-navigation、sidebar-modules | 站点资料、公告和两种导航配置可见 |
| 个人站 | 首页、about、pricing、pricing/test、rankings、privacy-policy、user-agreement | 核对导航、模型筛选、未知模型返回入口、排行、空白声明提示。移动菜单按 Escape 后焦点回到触发按钮 |
| 个人站 dashboard | overview、models、flow | 引导、分析和流量视图可达 |
| 个人站 | keys、playground、profile、security、wallet、invoices | 核对空密钥列表、调试台输入区、账户、安全、钱包和发票操作 |
| 个人站 usage-logs | common、drawing、task | 日志筛选和任务类别切换可见 |
| 个人站 | sign-in、sign-up、forgot-password、reset、user/reset、otp、register、oauth/github | 核对登录和恢复表单。缺少挑战或外部回调参数时回登录页，旧注册路径到注册页 |
| 个人站 | chat/demo、chat2link | 未配置预设时分别核对返回控制台和跳转提示 |
| 个人站 | 401、403、404、500、503 | 五种状态对应的错误或维护提示及后续操作可见 |
| 企业站 | sign-in、sign-up、forgot-password、user/reset、security | 表单、安全入口和标题可见 |
| 企业站 dashboard | overview | 管理员用触摸与键盘切换概览、成员、模型、密钥、用量、账本、对账七个标签。停用和员工权限由组件测试覆盖 |

本轮检查覆盖页面加载、返回落点、空态和选定交互。没有逐个提交所有业务表单，未使用真实客户数据、商户、外部登录或聊天服务。模型详情使用缺失模型，测试 Demo 只检查登录入口。浏览器未执行真实身份验证和线上发布，组件测试检查组保存和发布请求。服务端授权及实际生效另见权限组的验证记录。
