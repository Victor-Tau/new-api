# 定制特性

本仓库基于 [QuantumNous/new-api](https://github.com/QuantumNous/new-api) 二次开发，并定期合并上游。本页列出相对上游提交 `bd43861af` 的定制内容。合并上游或清理代码时，请先核对这里，避免误删。

各版本的变更记录见 [CHANGELOG.md](../../CHANGELOG.md)。

## 站点与企业

1.0.0 将平台、个人站、企业站和共享模型服务分成四个进程。前三者使用独立的 HTTPS 来源和数据库。平台内置管理前端，两类客户前端分别部署。安装时用 `domain-init` [初始化空库](../deployment/deployment.md#业务域分库)，运行进程拒绝接管旧库。

| 特性 | 说明 | 主要代码 |
| --- | --- | --- |
| [站点与账号](./enterprise-multi-tenancy.md) | 管理入口固定为 `/platform/`，个人站默认为 `/retail/`。企业开户时分配专属路径，登录、激活、模型 Key 和账单均检查站点 | `router/site.go`、`model/site_binding.go`、`web/src/lib/site.ts` |
| 管理命令与请求日志 | 管理操作由所属站点执行。平台按授权合并个人站和企业站的[请求日志](../deployment/deployment.md#请求日志)，保留操作审计 | `internal/management/`、`controller/platform_logs.go` |
| 企业管理 | 平台创建或更换企业管理员并设置初始密码。企业管理员首次登录须改密，可在所属企业管理成员、分配模型组和消费上限 | `router/organization.go`、`model/organization.go`、`model/organization_members.go`、`web/src/features/enterprise/` |
| 合同与报价 | 对外模型清单与渠道白名单共同限定路由。按企业预览并发布浮动价或锁定价版本，支持组倍率和单模型例外 | `model/model_group_routes.go`、`model/organization_contract.go`、`model/contract_price.go` |
| 企业钱包 | 共享预付余额、成员周期和 Key 在同一事务内预留及结算。主库保留充值、消费、退款、冲正和预留流水 | `service/organization_funding.go`、`model/organization_charge.go`、`model/organization_report.go` |

## 用户与会员

以下个人业务沿用原分组和计费规则。企业使用独立合同与钱包。

| 特性 | 说明 | 主要代码 |
| --- | --- | --- |
| VIP 等级与成长值 | `VIP0`–`VIP5`，按滚动窗口（默认 365 天）内的充值和兑换累计成长值，自动升降级；管理员可调整成长值 | `model/user_growth.go`、`model/vip_options.go`、`common/vip-group.go` |
| VIP 充值折扣 | 各等级有独立的充值倍率，默认从 `VIP1` 的 0.99 到 `VIP5` 的 0.90 | `common/topup-ratio.go` |
| 邮箱优惠分组 | 按已验证邮箱的域名后缀加入优惠分组，保留原有 VIP 等级，例如 `VIP2-edu` | `model/email_group.go` |
| 邀请奖励与推荐返利 | 受邀用户付费充值或兑换后给邀请人返利；按配置的延迟自动到账，可按用户设置权限和比例 | `model/referral.go`、`controller/referral.go` |
| Pebble 头像 | 用户可配置的生成式头像 | `model/pebble_avatar.go` |
| 月度消费排行榜 | 北京时间当月消费前 10 名，用户名只返回首尾字符 | `controller/usedata_monthly_ranking.go` |

## 支付与邮件

| 特性 | 说明 | 主要代码 |
| --- | --- | --- |
| Stripe 充值 | 报价与 Checkout 使用同一规则；支持小额服务费和免收门槛、精简格式（thin）事件，订单按 Checkout Session ID 关联 | `controller/topup_stripe.go`、`setting/payment_stripe.go` |
| [电子发票](../guides/api-endpoints.md#电子发票) | 以本账户已核实的 Stripe 人民币实付减去已开和待审金额计算可开票额度。当前暂不支持充值退款，未接入退款接口。每笔申请可附一份仅申请人可下载的 PDF | `model/invoice.go`、`controller/invoice_payment.go`、`web/src/features/invoices/` |
| 原站记账 | 个人站按钱包或订阅预留并结算，启用钱包写入回执。业务服务拒绝启用 `BATCH_UPDATE_ENABLED`。执行结果不明时保留预留，按尝试号核对 | `model/wallet_settlement.go`、`model/shared_relay.go`、`controller/shared_relay.go` |
| 邮件模板 | 注册和找回密码使用统一的 HTML 模板，插图随邮件内嵌发送 | `service/email_template.go`、`common/email_mime.go`、`web/email_assets.go` |

## 中转与渠道

| 特性 | 说明 | 主要代码 |
| --- | --- | --- |
| 配置发布与共享执行 | 平台向两站和模型服务发布版本化配置。客户站负责授权和计费，内网模型服务按渠道编号读取[本地凭据](../deployment/environment-variables.md#渠道和回执)，连接上游并返回响应和用量 | `internal/publication/`、`internal/sharedrelay/`、`internal/mesh/` |
| 中转范围 | 已移除任务和请求插件。个人站保留原生 Midjourney，旧任务只供核账。合并上游时保留[已停用的渠道编号](../guides/channel-settings.md)和旧回执，避免重启旧任务 | `constant/channel.go`、`model/task.go`、`internal/sharedrelay/journal.go` |
| 入站会话与风险审计 | 记录客户端会话标识，按上游结构化错误码记录或封禁同一用户的会话 | `common/inbound_session.go`、`service/risk_audit.go`、`model/risk_audit.go`、`web/src/features/risk-audit/` |
| 远程 Rust 网关管理 | 超级管理员用预配置的 SSH 别名维护类型 65 的独立传输服务 | `internal/cprgateway/`、`cpr-transfer/`、`web/src/features/cpr-gateways/` |
| Rust 文本计数 | [TokenKit](../../tokenkit/README.md#rust-分词) 加速 GPT 与 o 系列分词以及其他模型的文本估算，保留纯 Go 回退 | `tokenkit/rust/`、`tokenkit/count_rust.go` |
| Codex 模型目录 | `GET /retail/v1/codex/models`，只返回当前令牌可用的渠道模型 | `controller/codex_models.go` |
| 强制服务等级 | 渠道可为全部或指定的上游模型强制设置 `service_tier`，并选择是否加收费用 | `relay/service_tier.go` |
| 仅限 Responses WebSocket | 渠道可拒绝 HTTP Responses 请求；没有其他可用渠道时返回 `426 Upgrade Required` | `middleware/distributor.go`、`relay/responses_websocket.go` |
| 透传时应用模型映射 | 开启请求体透传后，渠道模型映射仍然生效 | `relay/service_tier.go`、`pkg/modelmapping/` |
| 请求识别 | 日志标记 Codex 子代理请求以及 Codex、Claude 的上下文压缩请求 | `relay/common/responses_observation.go`、`relay/common/relay_info.go` |
| 错误详情 | 日志接口和导出返回结构化的 `error_detail` | `controller/log.go` |

渠道侧的配置方法见[渠道额外设置](../guides/channel-settings.md)。

## 接口

| 接口 | 权限 |
| --- | --- |
| `GET /retail/api/user/self/growth` | 登录用户 |
| `GET /retail/api/user/referral/permissions`、`GET /retail/api/user/referral/invitees`、`GET /retail/api/user/referral/rebates` | 登录用户 |
| `GET`、`POST /retail/api/invoices` 及子路由 | 登录会话，限定本人 |
| `GET /platform/api/invoice-management`、`POST /platform/api/invoice-management/:id/{issue,reject,pdf}` | 管理员登录会话 |
| `GET /retail/api/data/users/monthly-ranking` | 登录用户 |
| `PUT /platform/api/user/:id/growth` | 管理员 |
| `GET`、`PUT /platform/api/user/:id/referral` | 管理员；修改需要二次验证 |
| `PATCH /platform/api/option/vip`、`PUT /platform/api/option/referral` | 超级管理员 |
| `GET /retail/v1/codex/models` | API 令牌 |

企业管理、模型组、合同及对账接口见[企业多租户与模型分组](./enterprise-multi-tenancy.md)第 7.3 节。

## 系统配置项

超级管理员可在「C端管理 → VIP 管理」调整会员等级、邮箱优惠规则和充值倍率，在「模型服务」核对模型基准定价、权限矩阵和组内渠道。个人用户可拥有多个权限组，只使用一个定价组。在「C 端管理 → 零售价目组」维护和比较各组单价，在「用户管理」调整权限、定价组和折扣。修改需要发布的配置后，仍须预览并发布配置。旧版系统设置中的三项书签会自动跳转到对应页面。

以下选项保存在各业务域数据库的 `options` 表中。

| 选项 | 用途 |
| --- | --- |
| `VipTierSetting` | VIP 开关、窗口天数和等级门槛 |
| `EmailGroupRules` | 邮箱后缀与分组的对应规则 |
| `TopupGroupRatio` | 各分组的充值倍率 |
| `ReferralDefaultRebateRate` | 默认返利比例，单位为万分之一 |
| `ReferralRebateExchangeRates` | 各币种对美元的汇率 |
| `ReferralRebateDelayHours`、`InvitationRewardDelayHours` | 返利和邀请奖励的到账延迟（小时） |
| `InvoiceMinimumCNY` | 单张最低开票金额，单位元，默认 500，最多两位小数 |
| `StripeSmallTopUpFeeSettings` | Stripe 小额服务费和免收门槛 |

## 构建与语言

- 服务端二进制和容器镜像只发布 Linux amd64。
- 开发时优先[本地编译和测试](../deployment/local-development.md#本地验证)，推送后由 GitHub Actions 完成多库验证。[CI](../../.github/workflows/ci.yml) 和 [CPR 验证](../../.github/workflows/cpr.yml) 只做检查，不发布或部署。正式服务端构建和发布由[同一工作流](../../.github/workflows/release.yml)完成，见[发布流程](../deployment/deployment.md#维护者发布)。
- 控制台和后端只保留英语和简体中文。
