# constant 包 (`/constant`)

该目录仅用于放置全局可复用的**常量定义**，不包含业务逻辑。

## 当前文件

| 文件 | 说明 |
| --- | --- |
| `api_type.go` | 上游适配器类型 `APIType*` |
| `azure.go` | Azure 相关常量，如 `AzureNoRemoveDotTime`（控制删除 `.` 的截止时间） |
| `cache_key.go` | 缓存键格式字符串及 Token 相关字段常量 |
| `channel.go` | 渠道类型 `ChannelType*`、默认 Base URL 和渠道名称 |
| `context_key.go` | `ContextKey` 类型及请求上下文键 |
| `endpoint_type.go` | 端点类型，转引自 `relaykit/types` |
| `env.go` | 启动时由环境变量填充的全局变量 |
| `finish_reason.go` | `finish_reason` 常量，转引自 `relaykit/types` |
| `midjourney.go` | Midjourney 错误码、动作常量及动作映射 |
| `multi_key_mode.go` | 多密钥渠道的选取方式：随机或轮询 |
| `setup.go` | 系统是否已完成初始化（`Setup`） |
| `task.go` | 任务平台、动作常量及插件系统开关 |
| `waffo_pay_method.go` | Waffo 支付方式结构及默认列表 |

## 使用约定

1. `constant` 包**只能被其他包引用**（import），**禁止在此包中引用项目内的其他自定义包**。仅允许引用 **Go 标准库**和独立模块的 `relaykit/types`。
2. 不允许在此目录内编写任何与业务流程、数据库操作、第三方服务调用等相关的逻辑代码。
3. 新增类型时，请保持命名语义清晰，并在本 README 的 **当前文件** 表格中补充说明，确保团队成员能够快速了解其用途。

> ⚠️ 违反以上约定将导致包之间产生不必要的耦合，影响代码可维护性与可测试性。请在提交代码前自行检查。
