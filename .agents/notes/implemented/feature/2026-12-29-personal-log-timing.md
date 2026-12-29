# Agent Note: 个人用量日志区分首个 SSE 事件与首次正文写出

Status: implemented

## Problem

流式请求可能先返回创建事件，随后只调用工具，整轮都没有正文。WebSocket 也记录首个业务事件。把这些时间都显示成首字延迟，会让用户把工具开始执行或连接协议的差异误读成正文生成速度。

## Decision

[流式处理](../../../../relay/helper/common.go)分别记录正文和工具输出。[userLogTiming](../../../../model/log_other.go) 在读取个人日志时只选取非负的实测数值，保留零，省略缺失值。

- 所有请求可返回 `elapsed_ms`。
- 流式请求可返回 `first_text_ms`。首次工具调用不能填补缺失的首字时间。
- 仅对流式且 `transport` 为 `sse` 或空的记录返回 `first_event_ms`。空值兼容未写传输类型的历史 HTTP 日志。WebSocket 不展示首 SSE。

筛选发生在服务端。个人列表和导出使用相同口径，管理员详细时间线保留各次尝试的信息。

## Alternatives considered

- 保留通用首输出时间，纯工具请求也有一个便于比较的响应指标。但工具调用可以早于正文，无法表示首次写出文字的时刻。可对照 `59cbed905` 对列表与移动端的修改。
- 只返回首 SSE 和总耗时，字段少且能直接观察连接开始返回事件的时间。但创建事件和首段正文可能相隔数秒，WebSocket 也缺少可比较的正文指标。`4a38512e5` 补入独立的实测首字字段。

## Consequences

新增内部计时字段不会自动进入个人日志。若要开放一项指标，需要同步修改服务端筛选、列表和导出。首字只表示网关成功写出正文，客户端实际显示时间还受网络和渲染影响。统计首字延迟时应单独报告有效样本数。

## Verification

[TestUserLogTimingOnlyExposesFirstSSEFirstTextAndTotal](../../../../model/log_format_test.go) 用首事件 0 毫秒、工具调用 19 毫秒、正文 27 毫秒的样本验证零值和首字，另覆盖纯工具、WebSocket 和异常字段。[日志导出用例](../../../../controller/log_export_test.go)和[前端导出用例](../../../../web/src/features/usage-logs/lib/__tests__/export.test.ts)可交叉核对个人视图的字段范围。
