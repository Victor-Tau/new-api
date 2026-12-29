# Agent Note: TokenKit 用 Rust 加速文本计数，按 Go 的计数规则回退

Status: implemented

## Problem

[预扣前的请求计数](../../../../relay/request_billing.go)会影响请求能否发往上游。长代码输入的分词耗时可观，同一请求在不同构建中仍须得到相同的 token 数。即使估算只差一个小数位，向上取整也可能相差一个 token。

## Decision

启用 `tokenkit_rust` 和 cgo 时，[Go 调用层](../../../../tokenkit/count_rust.go)把 GPT 和 o 系列的预分词、词表查询与 BPE 合并放进一次同步调用。[构建脚本](../../../../tokenkit/rust/build.rs)从独立 Go 模块导出词表和字符分类。估算路径按原顺序累加 Go 提供的权重，由 Go 统一取整。小于 32 字节的估算直接在 Go 中完成。

[原生函数](../../../../tokenkit/rust/src/lib.rs)遇到无效 UTF-8 时返回失败标记，仅本次调用回退到 Go。非空文本分词用零表示失败，估算用负数表示失败。Gemini 的纯空格输入可以合法地估算为零。缺少任一构建条件时使用[纯 Go 实现](../../../../tokenkit/count_go.go)。

## Alternatives considered

- **GPT 也用加权估算。** 一次字符扫描就能避开正则切分和 BPE 合并，但估算会改变预扣依据，无法保持与指定词表的计数一致。
- **只移植 BPE 合并。** 保留 Go 的切分器可缩小两套实现的差异。提交 `06cf9b066` 的 64 KiB Chat 基准中，合并函数仅占进程 CPU 采样的 6.55%，正则匹配占 45.15%，单改合并会留下主要开销。

## Consequences

[两核历史基准](../../../../docs/architecture/relay-performance.md#rust-分词与估算实测)中，64 KiB GPT-4o 输入两版均计 16,015 个 token，纯 Go 与 Rust 分词耗时中位数分别为 10.445 ms 和 1.758 ms。发布构建需额外链接 Rust 静态库。为限制并发原生线程，分词和估算共用模块初始化时按 `GOMAXPROCS` 设置的名额，满载时调用者等待。

## Verification

[对照测试](../../../../tokenkit/count_rust_test.go)中的 `TestRustMatchesGo` 直接检查原生计数，防止自动回退掩盖分词失败。`TestRustEstimateMatchesGo` 比较取整前的累加值。两者均用无效 UTF-8 核对失败标记和回退结果。[CI](../../../../.github/workflows/ci.yml) 分别检查启用原生库和默认构建的 TokenKit。
