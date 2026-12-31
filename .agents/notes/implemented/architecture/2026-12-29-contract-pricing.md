# Agent Note: 企业按显式模型组授权，按合同版本重现价格

Status: implemented

## Problem

一个渠道可以同时承担两组业务。把渠道支持的全部模型授给任一组会扩大权限。若结算时再读现价，调价、换组或修改渠道映射就会改变已签约的价格。两者都可能造成账单和模型广场不一致。

## Decision

[站点和凭据](./2026-12-29-site-boundaries.md)确定企业与成员。[统一授权](../../../../model/organization_authorization.go)依次核对生效合同、成员、Key 和平台允许范围。路由只取对外模型清单与白名单渠道能力的交集。缓存确认两份输入都没变才复用。重试、亲和、指定渠道和 WebSocket 事件均受此限制。

[合同发布](../../../../model/organization_contract.go)在企业事务内核对预期版本、半开区间和预览摘要。[企业与个人站共用渠道和模型](./2026-12-30-organization-database.md)，价格方式由各企业合同决定。省略价格方式时按锁价处理，避免个人基准价调整意外传入企业报价。续约表单沿用上一版的方式，允许显式选择浮动价。组禁用先于单模型例外。倍率只选一次，零表示免费。浮动价每次重新报价。锁价保存[可执行规则](../../../../model/contract_price.go)，包括表达式版本、旧单价、单位、工具费、继承倍率和[强制服务等级](../feature/2026-12-12-forced-service-tier.md)。渠道 ID、类型和配置摘要识别计价变体。报价缺失或损坏时拒绝。渠道密钥不进入快照。

切换到[模型权限组](./2026-12-31-model-permissions.md)时，企业站先将旧组的非单位倍率写入原先继承该值的合同组，再把投影中的组倍率归一。显式倍率、单模型例外、合同方式和已锁定的可执行快照保持原值。

## Alternatives considered

- 复用个人分组能省下关联表，但同名组和个人优惠会改变企业授权和费用。
- 只存定价版本号可以减少存储。平台覆盖旧规则后，版本号无法重算用量阶梯或附加费。

## Consequences

请求放行后，[企业钱包与结算](./2026-12-29-organization-ledger.md)保留当次候选价格，追加预留只使用仍获授权的候选。

合同需要保存每个获准变体的价格内容。[个人零售定价和消费折扣](../feature/2026-12-31-retail-pricing.md)不参与企业报价和结算。更换映射或渠道配置可能要求重新签约。读取授权和发布时增加主库查询。现有 [CPR 满载回退](../bug-fix/2026-12-28-cpr-capacity-fallback.md)只解决特定传输的容量问题，切换渠道仍需独立通过授权。

## Verification

[模型组测试](../../../../model/model_group_test.go)的 TestExplicitModelGroupRouting、TestOrganizationCandidates 和 TestContractExpressionAndLegacySnapshots 检查同渠道隔离、Auto 收窄、撤权与删除原定价后的重算。[调价回归](../../../../model/organization_contract_test.go)的 TestContractFloatingAndLocked 检查预览过期、签约价格和版本隔离。[路由测试](../../../../router/site_test.go)的 TestOrganizationKeyCatalogAndSelection 覆盖目录、映射和选路。真实多库锁竞争留给 CI。
