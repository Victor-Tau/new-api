# Agent Note: 企业钱包、员工周期和 Key 共用一笔交易

Status: implemented

## Problem

两名员工可能各自有足够的月额度，企业余额却只够其中一笔。流式和异步请求的实收要在放行后才知道。期间可能跨月、离职、重试或换合同。若预留和结算分别查用户余额、倍率或订阅，新请求会挤占在途资金，重复通知还可能再次扣款。

## Decision

[主库事务](../../../../model/organization_charge.go)先锁企业钱包，再依次检查员工周期、Key 和请求记录。SQLite 在读前取得写事务，用条件更新和受影响行数判断冲突。预留只占用可用额度。结算按实际费用入账，超出上限后拒绝新请求。退款引用原实收，回到首次放行的周期。资金操作只追加流水，企业和操作号确定唯一回执，重放还需核对业务内容。

[计费会话](../../../../service/organization_funding.go)连同 Key 一起处理。首次放行保存[合同候选报价](./2026-12-29-contract-pricing.md)。换组前复查授权并按目标总额追加预留。实时分段按事件去重，终态只扣差额。异步任务终态与资金变更在同一笔事务中保存。未知结果或快照损坏保留占用，等待核对。

[对账](../../../../model/organization_report.go)按入账时间累计余额变动，按请求归属周期统计员工净消费。日志投递按流水事件和接收端记录进度。独立日志库不可用时仍能查账。[平台请求日志](./2026-12-30-platform-request-logs.md)只读取已投递的账本事件。ClickHouse 镜像通过[按排序键去重的查询](https://clickhouse.com/docs/engines/table-engines/mergetree-family/replacingmergetree)读取回补结果。

## Alternatives considered

- 先给员工分配个人余额能复用现有扣费。员工没有使用的额度会离开企业资金池，离职和调额都要额外调账。
- 等待日志库写入再提交主库可以缩短展示延迟。双库无法共同确认提交结果，日志故障还会阻塞资金结算。

## Consequences

[共享模型执行](./2026-12-30-shared-relay.md)沿用企业结算号复核迟到回执，只有原站修改预留和正式流水。

[账号资料分库](./2026-12-30-organization-database.md)保留主库成员关系和用户 ID，资金写入沿用同一主库事务。同一企业的资金写入按钱包串行，事务内不得请求上游。待核对记录长期占用额度，运维须核查上游回执。企业流水与个人[开票预留](../feature/2026-12-29-invoice-reservations.md)分别记账。欠费会阻断全企业新调用，已放行请求仍须结清。

## Verification

[三层额度测试](../../../../model/organization_charge_test.go)检查两人争抢、实收超预估、跨月、冲正、回执丢失和对账恒等式。[中转与任务测试](../../../../router/organization_relay_test.go)检查上游收到请求时的预留、换组、撤权及任务原价结算。[日志测试](../../../../model/log_test.go)检查回补和重复投递。真实多库和 ClickHouse 由 CI 验证。
