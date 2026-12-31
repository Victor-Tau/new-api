# Agent Note: 个人账单按零售组和有序折扣结算

Status: implemented

## Problem

同一位客户的不同密钥或重试请求可能走不同授权组和渠道。旧倍率由所选分组决定，会员升降级和绑定邮箱又会改写分组。只保留最终扣费无法核对模型用量的原价，也无法解释多种优惠的顺序。将用户归属随整张价目表发往后台还会让调价操作带回过期的个人设置。

## Decision

[个人站启动](../../../../internal/siteapp/run.go)首次生成 [RetailPricing](../../../../model/retail_pricing.go)，把每个旧账号默认线路的有效倍率固化为一个零售组。同一账号过去可以有不同密钥倍率，默认线路是无需选择密钥即可重现的价格。之后新用户继承 default。已保存的版本直接加载，重复启动不重建。两个管理页面共用版本号，个人站串行检查版本、新增用户和引用后写入同一个选项。[管理命令](../architecture/2026-12-30-management-commands.md)仍由平台授权，个人站执行。

每组按公开模型、[模型供应商](../../../../model/model_permission.go)、全局的次序取第一个系数。消费先应用唯一零售组，再按顺序应用当前等级、已验证邮箱匹配和手动授予的折扣。个人排序只调整已取得资格的项目。等级和[邮箱标记](../../../../model/email_group.go)与权限分开保存。升级前已有的有效邮箱组标记继续使用。仅有邮箱地址无法证明域名已经验证。

[请求报价](../../../../relay/helper/price.go)固定适用的零售组、各步倍率和额度单位。重试可以换渠道，个人折扣顺序保持不变。模型目录按可见授权组与渠道限制[可用报价](../../../../model/pricing.go)，切换用户时重新取价。中断后的[原站补投](../architecture/2026-12-30-shared-relay.md)只按保存的单价与可核对的用量重建账单。[原生任务](../../../../service/midjourney_relay.go)保留提交快照和实扣。日志分别记录基准美元、各步金额和实扣美元。退款记录正数，汇总时按日志类型减掉。旧任务缺少快照时不倒推基准。[企业合同](../architecture/2026-12-29-contract-pricing.md)使用合同快照及合同倍率。采购支出没有可靠来源，不计算利润。

[充值优惠](../../../../controller/topup.go)独立读写原有档位和会员倍率。缺省叠加，关闭后取实付较低的一项。订单保留预定额度和付款金额。Creem 固定商品用[单次折扣码](https://docs.creem.io/api-reference/endpoint/create-discount-code)传递差额，创建失败即停止下单，避免按原价发起付款。

[用户管理](../../../../model/retail_management.go)的每次变更只替换一种归属或调整一种资格。写入前在锁内读取完整规则，沿用价目表的版本校验，避免用户列表覆盖并发调价。未单独分配的账号按 default 筛选。[横向比较和用户预览](../../../../model/retail_preview.go)区分无报价和显式零价。比较列统一按一千输入 token 或一次调用展示。用户预览按实际授权的模型和渠道分别使用请求的服务等级、输入及输出量计算，保留逐项命中的倍率来源，最终价使用结算后的整数额度。预览不包含缓存、工具与多模态附加费。

[用户列表](../../../../internal/management/operations.go)与[详情](../../../../controller/retail_access.go)按请求报价的次序返回 `active_discounts`。同一份邮箱规则决定资格和 `discount_sources` 中的来源。管理员只能从用户列表更换定价组或增减手动折扣，支持批量操作。只有单个账号能提交个人顺序。排序保留暂时失去资格的旧条目，恢复资格后沿用原位置，重置则重新跟随全局顺序。

[设置接口](../../../../controller/option.go)只返回版本、两类规则和已被引用的组名。两个[规则页](../../../../web/src/features/system-settings/billing/retail-pricing-section.tsx)每次提交 `version` 和 `prices`、`discounts` 中的一项。个人站在同一把锁内核对版本并替换这一项，保留其余规则和全部 `customers`。持久化前校验所有引用，手动分配、个人排序或邮箱规则仍在引用的组禁止删除。旧版整份提交会被拒绝，已存配置可直接读取。

## Alternatives considered

- 在旧分组上继续叠加折扣可以保留按密钥报价，却会让权限调整、重试和切换密钥改变同一笔消费。
- 把用户的最终倍率直接存入账号可减少报价计算，但无法区分模型和供应商例外。等级变化时还须批量改写账号，而且无法回放折扣明细。
- 沿用整份选项可以简化页面保存，但仅移除分配表单仍会允许旧客户端在调价时改写归属，绕过用户管理的一次性验证。

## Consequences

切换定价组不更新密钥或权限。旧用户默认倍率已经包含原有的组合优惠，启用同名动态折扣前应先核对零售基价。规则和用户归属共用一个版本，管理员并发编辑时须重新载入。设置响应不再随用户数增长，个人站仍需在保存时检查整份归属。支付网关的税费、支付币种精度和商户权限仍需按实际账户核对。

## Verification

- [PostgreSQL 迁移和报价用例](../../../../model/user_growth_test.go)用 TestRetailMigrationFreezesLegacyDefaultRoute 和 TestRetailPricingAndDiscountOrder 核对重复启动、显式零价、供应商优先级和 100 美元经两种顺序折至 7.60 美元。
- [跨组重试](../../../../relay/helper/price_test.go)及[异步结算](../../../../service/task_billing_test.go)核对钱包、预留、实扣和退款。[分域命令](../../../../controller/user_manage_test.go)检查平台权限、版本冲突及重载。[个人站数据库用例](../../../../model/domain_database_test.go)在重启后分别补写两次 Midjourney 消费与退款，独立日志库各保留一条等额记录。
- [支付用例](../../../../controller/topup_quota_limit_test.go)检查两类优惠同时命中、单独命中和均未命中。Creem 以模拟 HTTPS 传输核对下单，未向真实商户发起付款。[页面测试](../../../../web/src/features/system-settings/billing/__tests__/retail-pricing.test.tsx)覆盖组设置、排序、大学生资格和独立充值开关。
- ISS-109 的管理用例覆盖部分写入、分配替换与权限隔离。[转发用例](../../../../router/shared_relay_test.go)按同样的输入和输出量核对用户预览和钱包变动。
- ISS-114 和 ISS-115 由 TestOwnedManagement 核对单侧调价、过期版本、引用保护、批量分配与重新加载后的个人顺序及报价。[列表测试](../../../../web/src/features/users/components/__tests__/group-filter.test.tsx)和[操作验证测试](../../../../web/src/features/users/components/__tests__/step-up-verification.test.tsx)核对折扣来源、空状态、个人排序和批量操作范围。
