# API 接入

## 准备

1. 在控制台添加渠道，填写上游密钥、模型和分组，并测试渠道。
2. 为模型设置价格，确认用户有可用额度或有效订阅。
3. 创建 API 令牌。令牌的分组和模型范围需包含要调用的模型。

客户端使用网关签发的令牌，不要使用上游密钥。

| 客户端类型 | Base URL | 鉴权 |
| --- | --- | --- |
| OpenAI 兼容 | `http://localhost:3000/v1` | `Authorization: Bearer <令牌>` |
| Anthropic | `http://localhost:3000` | `x-api-key: <令牌>` |
| Gemini | `http://localhost:3000` | `x-goog-api-key: <令牌>` 或查询参数 `key` |

```bash
curl --fail-with-body http://localhost:3000/v1/models \
  -H "Authorization: Bearer ${NEW_API_KEY}"
```

## 请求与会话标识

每次请求会收到 `X-Oneapi-Request-Id` 响应头。New API 新生成的值以 `newapi_` 开头，Responses WebSocket 的每一轮使用带轮次后缀的独立 ID。已有记录和上游返回的请求 ID 保持原样。

要按会话识别多轮调用，客户端可在 HTTP 请求或 WebSocket 握手中提供 `Session-Id`，也接受 `Session_id` 和 `X-Session-Id`。推荐使用连字符，避免中间代理丢弃含下划线的头。只使用不含个人信息的独立会话标识，禁止填写令牌、Cookie 或登录凭据。值区分大小写，最多 256 字节，不能含空白、逗号及不可打印字符。不同头的值如有冲突，系统不会任选一个入库。

消费和错误日志开启时，入站会话 ID 原值按日志保存策略写入 PostgreSQL 的 `logs.inbound_session_id`。本人与有查看权限的管理员可在请求 ID 下查看和复制。共享 API 令牌的日志查询不返回该字段。缺失时不从请求体、亲和键、对话 ID 或登录会话推断。启用[风险审计](./channel-settings.md#风险审计)后，命中事件会在主库单独保留。

## 端点

| 接口 | 端点 |
| --- | --- |
| 模型列表 | `GET /v1/models`、`GET /v1/models/{model}`、`GET /v1beta/models` |
| Codex 模型目录 | `GET /v1/codex/models` |
| OpenAI Chat Completions | `POST /v1/chat/completions` |
| OpenAI Responses | `POST /v1/responses`、`POST /v1/responses/compact`、`GET /v1/responses`（WebSocket） |
| OpenAI Completions | `POST /v1/completions` |
| Anthropic Messages | `POST /v1/messages` |
| Gemini | `POST /v1beta/models/{model}:generateContent`、`:streamGenerateContent` |
| Realtime | `GET /v1/realtime`（WebSocket） |
| 图片 | `POST /v1/images/generations`、`POST /v1/images/edits` |
| 音频 | `POST /v1/audio/speech`、`/v1/audio/transcriptions`、`/v1/audio/translations` |
| 向量与重排序 | `POST /v1/embeddings`、`POST /v1/rerank` |
| 内容审核 | `POST /v1/moderations` |
| 任务插件 | `POST /v1/tasks/{pluginKey}`、`GET /v1/tasks/{taskId}`、`GET /v1/tasks/{taskId}/artifacts` |
| Midjourney | `/mj/submit/*`、`/mj/task/{id}/fetch` |

插件还可以声明自己的路由。请求和响应格式见 OpenAPI 描述文件：[模型接口](../openapi/relay.json)、[管理接口](../openapi/api.json)。

能否使用某个端点取决于渠道、上游模型和协议转换路径。文件、微调和 `POST /v1/images/variations` 接口未实现。

## 常见状态码

| 状态码 | 含义 |
| --- | --- |
| `401` | 令牌无效，或所属用户已删除 |
| `403` | `session_blocked` 表示当前账户的该入站会话已被封禁，请联系管理员 |
| `404` | 可用分组中没有配置该模型 |
| `426` | 匹配的渠道只接受 Responses WebSocket |
| `429` | 触发限流 |

管理 API 使用登录会话或个人访问令牌（PAT），见[用户鉴权与登录会话](../architecture/authentication.md#pat-调用契约)。
