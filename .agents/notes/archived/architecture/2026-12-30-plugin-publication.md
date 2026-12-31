# Agent Note: 按发布版本装载插件和请求规则

Status: implemented
Archived: 2026-12-31

## Problem

[分域运行](./2026-12-30-domain-services.md)后，管理平台、两个客户站和执行服务各自装载内置插件。若只同步渠道，客户站可能按旧脚本计价，执行服务又按另一版转换请求。若把所有阶段重跑一次，入口过滤、回复掩码和报告还会重复执行。

## Decision

[发布程序](../../../../internal/publication/plugins.go)在同一数据库快照中选择已激活且启用的覆盖脚本、内置插件禁用清单、任务插件总开关和生效的请求实例。预览保留脚本标识、摘要和绑定范围，隐藏源码与实例配置。渠道凭据独立保存在执行端。只有负责对应阶段的服务取得实例配置，报告和回复专用的服务密钥留在客户站。安装时核对脚本摘要和版本声明，用[候选注册表](../../../../pkg/jsplugin/policy.go)核验路由、实例配置和计价规则。持久化成功才替换生效版本。请求处理独立于任务插件总开关，仍受单项开关约束。

[原站](../../../../controller/shared_relay.go)执行初始入口、回复过滤和最终报告。[执行服务](../../../../internal/sharedrelay/native.go)根据授权绑定的模型、组以及本地渠道重新确定后续阶段。只有首次绑定到本次尝试的实例再执行入口处理。任务提交由执行端检查最终的上游请求体。普通 HTTP 和任务调用仅在执行时传回插件步骤和受限记录，插件处理结果不写入[执行回执](./2026-12-30-shared-relay.md)。Responses 长连接逐轮恢复对应版本的计划。

[管理操作](./2026-12-30-management-commands.md)向两个客户站分别读取在途任务数量。每次管理请求只取一组汇总，关闭插件时若任一站离线就不能据此假定未被使用。系统任务面板默认读取平台任务，切换来源时重新查询任务和历史。历史清理与日志清理使用同一来源完成确认、执行和进度查询。

## Alternatives considered

逐站轮询平台插件表无法把脚本与渠道、价格一起回退。把管理员输入的实例清单交给客户端再传给执行端，也无法证明每次调用都使用了该版本的必选规则。

## Consequences

发布版本包含执行代码和按阶段筛选的插件配置，需要限制发布权限和文件访问。安装不接受摘要不符、编译失败或路由冲突的覆盖。整份配置仍须满足发布大小限制。插件的外部服务依赖和真实供应商凭据需要在部署环境验证。

## Verification

[发布测试](../../../../internal/publication/plugins_test.go)覆盖版本筛选、预览隐藏、分阶段配置、总开关独立性、篡改拒绝和恢复内置版本。[请求测试](../../../../relay/requestplugin/requestplugin_test.go)和[执行测试](../../../../internal/sharedrelay/plugin_test.go)覆盖未重复执行的入口、后绑定组、渠道绑定、任务出口和执行前拒绝。配置隔离 PostgreSQL 后运行 `go test -count=1 ./internal/publication ./internal/sharedrelay ./internal/management ./relay/requestplugin -run '^Test(PluginPublication|Management|ResumePublishedAttempt|NativeEgressRejection)$'`。
