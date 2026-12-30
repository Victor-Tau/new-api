# Agent Note: 数据看板按调用方统计四服务间的请求

Status: implemented

## Problem

[四个服务](../architecture/2026-12-30-domain-services.md)之间一次模型请求可能包含方案、执行、回执和确认。[请求日志](../architecture/2026-12-30-platform-request-logs.md)只记录业务结果，缺少管理操作和配置投递。用消费条数填充所有连线会混淆服务开销和用户调用。

## Decision

[发送入口](../../../../internal/mesh/mesh.go)在凭据和请求校验通过后、调用 HTTP 客户端或发起 WebSocket 握手前累加一次。每次重试、失败和后台投递都计数。帧和响应不计数。两个架构图查询操作不计数，仍经[管理命令](../architecture/2026-12-30-management-commands.md)授权和审计。

[计数器](../../../../internal/mesh/calls.go)只按固定目标服务区分。平台维护到个人、企业和模型服务的三条连线。两站各自维护到模型服务的计数。模型服务无客户库，图中不推算外部供应商调用或数据库读写次数。

[平台接口](../../../../controller/dashboard_architecture.go)只接受管理会话。按 `retail:logs` 和 `organization:logs` 并行读取有权查看的原站计数，须至少获准查看一站。平台到模型服务的计数还需 `channel:read`。原站只返回一个整数，权限被拒时请求失败。未授权字段省略，原站超时或异常时该站的 `to_relay` 为 null，平台本地计数仍可读。零表示实测无调用。

[系统架构](../../../../web/src/features/dashboard/components/architecture/service-map.tsx)按容器宽度切换方向。左上角图例随容器换行，灰色虚线表示管理与配置，蓝色实线表示两站向模型服务发起的调用。各节点列出服务职责和存储，内部步骤没有独立计数。五条跨服务连线标出次数，辅助文本保留方向和完整数字。仅有企业日志权限时，侧栏提供系统架构入口，隐藏个人分析看板。

## Alternatives considered

- 管理审计、发布确认与结算回执可以跨重启保留，但三者记录的时点不同，无法覆盖握手、轮询和传输失败。
- 逐次写入独立统计表便于历史分析，但会在每次内部请求上增加存储开销和故障依赖。当前只展示运行中的累计次数。

## Consequences

每个进程使用固定数量的原子计数器，无须跨库查询或保存客户标识。重启调用方会清零它发出的所有连线，各站采样时间可不同。若支持多副本或历史区间，需按实例和时间汇总后再展示。

## Verification

[计数测试](../../../../internal/mesh/mesh_test.go)核对目标、握手和自查询排除。[四进程测试](../../../../internal/siteapp/process_test.go)验证配置发布、模拟任务上游、重复读取、客户站拒绝以及企业服务离线。[前端测试](../../../../web/src/features/dashboard/components/architecture/__tests__/service-map.test.tsx)核对有向连线、零值、权限、语言切换和重试。

按[本地多库步骤](../../../../docs/deployment/local-development.md#企业站验证)准备独立测试库与命令目录后，PostgreSQL 18.7 上的 `GOWORK=off go test -v -count=1 ./internal/siteapp` 通过。仅获企业日志授权的管理员只能读企业两条连线，不能取得个人站和渠道计数。浏览器使用模拟数据检查 320、390、900 和 1340 像素宽度，连线数字与节点标题无重叠。
