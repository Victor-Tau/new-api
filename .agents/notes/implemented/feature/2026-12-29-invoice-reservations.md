# Agent Note: 开票额度按实付核算，待审申请先占用额度

Status: implemented

## Problem

同一笔充值有标价、钱包到账额度和实际支付金额。三者可能不同。两张申请表还可能同时看到相同的可用金额，审核时付款凭证也可能发生变化。如果只按下单时的报价或提交表单时的余额开票，票面总额可能超过实付。

## Decision

[付款凭证](../../../../model/invoice_payment.go)只计入本账户成功的 Stripe 充值，要求有支付意图标识和已核实的人民币实付金额，单位为分。历史订单可通过唯一匹配的到账日志或关联返利结算记录筛选。实付金额取自[对账](../../../../controller/invoice_payment.go)时与客户和订单匹配的 Stripe Checkout 会话。开票不改变钱包。

[invoiceBalance](../../../../model/invoice.go) 从实付中减去已开和待审总额，展示值最低为零。读取使用同一只读快照。版本包括最新申请 ID，即使一笔申请撤回后余额回到原值，之前的表单仍然过期。

申请和开票审核通过 `withInvoiceAccount` 锁定用户行。申请时重新核对版本、下限和可用金额。审核时再锁定待审记录，并检查**截断到零之前**的差额。差额为负表示实付已不足以覆盖全部占用，此时拒绝开票。撤回和退回释放待审占用。

## Alternatives considered

- `cc0019656` 中的余额查询直接分别读取实付和申请，不必建立额外事务。但并发写入可能使两个汇总来自不同时点，表单拿到的额度和版本缺少一致的依据。
- 直接扣除 Stripe 退款能自动反映外部退款。`034f512fa` 移除了这条处理路径，当前产品不支持充值退款，缺少完整的退款核对流程。把部分退款信息当作完整记录会让财务误判可开金额。

## Consequences

企业消费使用[独立流水](../architecture/2026-12-29-organization-ledger.md)，不能增加个人可开票额度。

并发申请不能重复使用同一版本。用户有时需要刷新后重新提交，同一账户的审核与凭证写入也会相互等待。外部退款不会自动减少额度，财务必须另行核对。若引入退款，要同时重审凭证、额度版本和待审占用的处理方式。

## Verification

[TestInvoiceMigrationAndReservations](../../../../model/invoice_test.go) 覆盖两个申请共用一个版本、撤回后旧表单失效、凭证缩水阻止开票和钱包额度保持不变。[TestLegacyStripeInvoiceCheckoutRequiresExactCreditLogAndPayment](../../../../controller/topup_quota_limit_test.go) 中，历史到账日志的金额是 999，匹配的会话实付 81,230 分。断言写入的实付值是 81,230 分。
