# Agent Note: 强制服务等级按本次渠道的最终上游模型匹配

Status: implemented

## Problem

多个客户端别名可以指向同一个上游模型，同一别名也可能在渠道重试时换到另一个模型。渠道提供免费加速时，上游要收到指定等级，但客户不应承担该等级的附加费。若沿用上次尝试的等级，预扣和结算就可能按另一个渠道的价格执行。

## Decision

每次选定渠道后，[ForcedServiceTier](../../../../relay/common/relay_info.go) 从当前请求上下文读取渠道策略和映射。预扣发生在 `InitChannelMeta` 之前，此时缓存的渠道信息可能仍属于上次尝试。指定模型列表匹配最终上游名或去掉推理后缀的基础名，基础定价仍用客户端模型。

[发送端](../../../../relay/service_tier.go)在参数覆盖后写入强制等级。JSON 透传也按需改写顶层 `model` 和 `service_tier`，保留原始请求供重试。日志记录发出的等级。

[计费表达式](../../../../pkg/billingexpr/run.go)通过 `param("service_tier")` 读取独立的覆盖值。`paid` 暴露强制值，由表达式决定是否加价。`free` 让参数按缺失处理，即使客户主动指定等级也一样。未命中策略时清除覆盖，恢复读取原始参数。覆盖值变化时，[PrepareTieredBillingForSelectedGroup](../../../../service/tiered_settle.go) 在发送前重新估价，结算沿用这次尝试的计费输入。

## Alternatives considered

- 按客户端模型名匹配（`2867aba0b`）方便管理员为不同别名分别配置等级。但同一上游模型每增加一个别名就要同步策略，且同一别名切换渠道后可能命中不适用的等级。
- 透传时保留原始模型名，只改强制等级（`35150cc2e` 的前一版），在只有模型映射时可以直接复用请求体。但上游收到的仍是别名，等级策略匹配的目标与实际请求就可能不同。

## Consequences

企业[合同报价](../architecture/2026-12-29-contract-pricing.md)保留签约时的等级规则，映射变化需要重新核对变体。

指向同一上游模型的别名共享等级策略。管理员无法在该渠道上仅凭别名区分加速待遇。需要改写的透传请求每次尝试都要另存一份请求体，未命中映射和强制等级的请求可直接复用原存储。

## Verification

[渠道重试与 WebSocket 用例](../../../../controller/responses_websocket_test.go)覆盖两条容易混淆的路径。`TestForcedServiceTierRetry` 逐次核对上游模型、等级及预扣和结算额度，并断言额度不足时返回 403、原预扣仍为 1500。`TestForcedServiceTierWebSocket` 断言免费加速时日志保留 `fast`，客户提交的 `priority` 加价规则未命中。
