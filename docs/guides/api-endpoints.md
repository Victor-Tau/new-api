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
| 模型列表 | `GET /v1/models`、`GET /v1/models/{model}`、`GET /v1beta/models`、`GET /v1beta/openai/models` |
| Codex 模型目录 | `GET /v1/codex/models` |
| Codex 独立搜索 | `POST /v1/alpha/search` |
| DeepSeek 搜索与抓取 | `POST /v1/tools/search`、`POST /v1/tools/fetch` |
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
| `503` | 模型已配置但没有可用渠道，或请求排队失败、等待超时、渠道并发达到上限 |

管理 API 使用登录会话或个人访问令牌（PAT），见[用户鉴权与登录会话](../architecture/authentication.md#pat-调用契约)。

## 电子发票

个人侧栏的「开发票」进入 `/invoices`，提示有附件且未确认下载的数量。管理侧栏的「发票管理」进入 `/invoice-management`，提示待审数。默认开具增值税电子普通发票。财务人员在外部完成开票后回到控制台登记结果，邮箱仅作为选填联系信息。常用抬头由本人选择保存在当前浏览器，按账户分开，使用共享设备时建议用完后移除。

在系统设置的「支付网关 → Stripe」配置单张最低金额，默认 500 元。发票数据和 PDF 随主库备份。

**当前版本暂不支持充值退款。** 发票功能未接入退款接口，也不订阅或查询 Stripe 退款事件。若在平台外退款，开票额度不会自动扣减，财务应在开票前自行核对。

可开票金额为 `max(0, 本账户已核实的 Stripe 人民币实付 − 已开票 − 待审核)`。例如实付 2,000 元、已开票 500 元、待审 600 元，可再申请 900 元，撤回待审申请后可再申请 1,500 元。

只认正式支付凭证，赠额、人工补单、钱包到账额度和卡面价格不计入。部分历史充值可通过唯一匹配的到账日志或订单关联结算记录定位，再按客户和 Checkout 会话向 Stripe 核实实付金额。每次查询额度最多核查一页 100 条已完成的会话，最多等待 4 秒。缺少实付凭证的订单暂不计入。申请、撤回、退回均不改变钱包余额。

### 用户 API

发票接口只接受控制台登录会话，金额字段以人民币分为单位。列表支持 `p`、`page_size` 和 `status`，状态可取 `pending`、`issued`、`rejected` 或 `withdrawn`。传入 `unconfirmed` 可筛选有附件且未确认的已开票记录。

| 接口 | 行为 |
| --- | --- |
| `GET /api/invoices/balance` | 返回实付、已开、待审、可用、单张最低金额和额度版本 `version` |
| `GET /api/invoices` | 分页查询本人记录 |
| `POST /api/invoices` | JSON 提交 `amount_cents`、`version`、`title_type`、`title`、`tax_id` 和 `email`。类型为 `individual`、`company` 或 `organization`，企业必须填税号。版本变化后须重新核对 |
| `POST /api/invoices/:id/withdraw` | 撤回本人待审申请，立即释放额度 |
| `GET /api/invoices/counts` | `unconfirmed` 为本人未确认数，`pending` 仅管理员能看到全站待审数 |
| `GET /api/invoices/:id/pdf` | 仅申请人可下载，不清除提醒 |
| `POST /api/invoices/:id/confirm` | 浏览器发起下载后单独确认，可重复提交 |

### 管理 API

| 接口 | 行为 |
| --- | --- |
| `GET /api/invoice-management` | 分页查询全站记录，管理页默认筛选待审 |
| `POST /api/invoice-management/:id/issue` | 再次核算实付和开票额度，登记已开票。使用 multipart 表单，可附 `invoice_number`（8 位或 20 位数字，全局唯一）和 `pdf` |
| `POST /api/invoice-management/:id/reject` | JSON 的 `reason` 必填，最多 500 个字符。退回后释放额度，申请人可带入原资料修改重提 |
| `POST /api/invoice-management/:id/pdf` | 通过 multipart 的 `pdf` 字段为已开票记录补传附件。每笔限一份 PDF，最大 5 MiB，上传后不可替换 |
