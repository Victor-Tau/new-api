# API 接入

## 准备

1.0.0 使用[三个独立的 HTTPS 来源](../deployment/deployment.md#站点入口和健康检查)。下例中，`admin.example.com` 用于平台管理，`user.example.com` 用于个人站，`biz.example.com` 用于企业站，`acme` 为开户时分配的企业路径。共享模型服务只接受内网调用。客户端须同时选对域名、站点路径和该站签发的模型令牌。无前缀的模型接口返回 404。

1. 平台管理员从 `https://admin.example.com/platform/` 登记渠道类型、地址、模型和分组，配置价格。部署人员仅在模型服务上按渠道编号设置 [`RELAY_UPSTREAM_CHANNEL_<ID>`](../deployment/environment-variables.md#渠道和回执)，核对渠道类型和实际地址。使用 Compose 时，重建 `relay` 容器加载凭据。上游密钥不得发给客户端。
2. 超级管理员在模型组页[确认发布](../deployment/environment-variables.md#本地构建和接入)，核对个人站、企业站和模型服务都已应用同一版本。使用交互登录插件时先完成授权，再测试渠道。配置有效期为 24 小时，须在到期前重新发布。
3. 个人用户从 `https://user.example.com/retail/` 登录，确认个人余额或订阅有效，在 `/retail/keys` 创建令牌。
4. 企业用户从 `https://biz.example.com/acme/` 登录，在「模型广场」查看获授权的组和生效价格，在「我的 API 密钥」中创建固定组或 Auto 令牌。企业账号的激活和授权步骤见[开户、管理与停用](../architecture/enterprise-multi-tenancy.md#3-开户管理与停用)。

以下地址采用默认个人站路径 `retail`。部署时如有调整，请替换为实际登记的路径。

| 客户端类型 | 个人站 Base URL | 企业站 Base URL | 鉴权 |
| --- | --- | --- | --- |
| OpenAI 兼容 | `https://user.example.com/retail/v1` | `https://biz.example.com/acme/v1` | `Authorization: Bearer <令牌>` |
| Anthropic | `https://user.example.com/retail` | `https://biz.example.com/acme` | `x-api-key: <令牌>` |
| Gemini 原生生成 | `https://user.example.com/retail` | 暂未开放 | `x-goog-api-key: <令牌>` 或查询参数 `key` |

若 SDK 自动拼接 `/v1`，请复制站点根地址。中文路径可用 UTF-8 百分号编码，例如 `https://biz.example.com/%E4%BC%81%E4%B8%9A1/v1`。将下例的站点根地址和令牌替换为同一站点的值。

```bash
SITE_ROOT=https://user.example.com/retail
curl --fail-with-body "${SITE_ROOT}/v1/models" \
  -H "Authorization: Bearer ${NEW_API_KEY}"
```

## 请求与会话标识

每次请求会收到 `X-Oneapi-Request-Id` 响应头。New API 新生成的值以 `newapi_` 开头，Responses WebSocket 的每一轮使用带轮次后缀的独立 ID。已有记录和上游返回的请求 ID 保持原样。

原站负责预留和结算。若连接中断、响应不完整或任务提交结果不明，请保留请求 ID，在原站核查用量和任务状态。重新提交会生成新的请求，可能再次计费。

要按会话识别多轮调用，客户端可在 HTTP 请求或 WebSocket 握手中提供 `Session-Id`，也接受 `Session_id` 和 `X-Session-Id`。推荐使用连字符，避免中间代理丢弃含下划线的头。只使用不含个人信息的独立会话标识，禁止填写令牌、Cookie 或登录凭据。值区分大小写，最多 256 字节，不能含空白、逗号及不可打印字符。不同头的值如有冲突，系统不会任选一个入库。

个人站开启消费和错误日志时，入站会话 ID 原值按日志保存策略写入 PostgreSQL 的 `logs.inbound_session_id`。本人与有查看权限的管理员可在请求 ID 下查看和复制。共享 API 令牌的日志查询不返回该字段。缺失时不从请求体、亲和键、对话 ID 或登录会话推断。启用[风险审计](./channel-settings.md#风险审计)后，命中事件会在主库单独保留。

## 端点

下表为默认个人站的完整请求路径。企业站开放的接口见下文。

| 接口 | 端点 |
| --- | --- |
| 模型列表 | `GET /retail/v1/models`、`GET /retail/v1/models/{model}`、`GET /retail/v1beta/models`、`GET /retail/v1beta/openai/models` |
| Codex 模型目录 | `GET /retail/v1/codex/models` |
| Codex 独立搜索 | `POST /retail/v1/alpha/search` |
| DeepSeek 搜索与抓取 | `POST /retail/v1/tools/search`、`POST /retail/v1/tools/fetch` |
| OpenAI Chat Completions | `POST /retail/v1/chat/completions` |
| OpenAI Responses | `POST /retail/v1/responses`、`POST /retail/v1/responses/compact`、`GET /retail/v1/responses`（WebSocket） |
| OpenAI Completions | `POST /retail/v1/completions` |
| Anthropic Messages | `POST /retail/v1/messages` |
| Gemini | `POST /retail/v1beta/models/{model}:generateContent`、`:streamGenerateContent` |
| Realtime | `GET /retail/v1/realtime`（WebSocket） |
| 图片 | `POST /retail/v1/images/generations`、`POST /retail/v1/images/edits` |
| 音频 | `POST /retail/v1/audio/speech`、`/retail/v1/audio/transcriptions`、`/retail/v1/audio/translations` |
| 向量与重排序 | `POST /retail/v1/embeddings`、`POST /retail/v1/rerank` |
| 内容审核 | `POST /retail/v1/moderations` |
| 任务插件 | `POST /retail/v1/tasks/{pluginKey}`、`GET /retail/v1/tasks/{taskId}`、`GET /retail/v1/tasks/{taskId}/artifacts` |
| Midjourney | `/retail/mj/submit/*`、`/retail/mj/task/{id}/fetch` |

个人站插件还可以声明自己的路由，客户端请求同样要加个人站前缀。若 OpenAPI 文档中的路径从协议段或 `api` 开始，请把对应站点根地址设为服务器地址。请求和响应格式见 [模型接口](../openapi/relay.json)、[管理接口](../openapi/api.json)。

能否使用某个端点取决于渠道、上游模型和协议转换路径。文件、微调和 `POST /retail/v1/images/variations` 接口未实现。

### 企业站

企业客户端使用企业站域名和企业路径，例如 `POST https://biz.example.com/acme/v1/chat/completions`。企业入口以[站点路由白名单](../../router/site.go)为准。

| 类型 | 企业站可用范围 |
| --- | --- |
| 目录 | 模型列表、详情及 Codex 目录。只返回当前成员与令牌获授权的模型 |
| 文本 | Chat Completions、Completions、Responses（不含 compact 和后台模式）、Anthropic Messages，支持相应的 SSE 和 Responses WebSocket |
| 其他 | Realtime WebSocket、向量嵌入、音频语音合成、转写及翻译 |
| 任务 | 通过 `POST /acme/v1/tasks/{pluginKey}` 提交受支持的任务。在同一企业路径查询结果和下载产物。自定义插件路径仅在个人站开放 |

企业成员使用控制台登录会话查询 `GET /acme/api/organization/overview`、`GET /acme/api/organization/usage` 和 `GET /acme/api/organization/ledger`。后两者可在路径末尾加 `/export` 下载筛选后的 CSV。普通员工只能查看本人记录，企业管理员还可在 `GET /acme/api/organization/reconciliation` 按入账时间对账。时间筛选用 `start` 和 `end` 传 Unix 秒，含起点、不含终点。暂停服务后，授权管理员仍可核对已发生的费用。

## 常见状态码

| 状态码 | 含义 |
| --- | --- |
| `400` | 路径编码有歧义，或提交的参数格式不合法 |
| `401` | 令牌无效，或所属用户已删除 |
| `403` | 无权访问、企业额度不足，或触发会话封禁。`session_blocked` 表示当前账户的该入站会话已被封禁，请联系管理员 |
| `404` | 站点未知、缺少前缀、站点未开放该路由，或可用分组中没有该模型 |
| `426` | 匹配的渠道只接受 Responses WebSocket |
| `429` | 触发限流 |
| `503` | 没有可用渠道、请求排队失败、等待超时、渠道并发达到上限，或共享执行所需的配置未生效、已过期或版本不一致 |

平台和企业管理 API 只接受所属站点的授权浏览器会话。个人站部分接口还接受个人访问令牌（PAT），见[用户鉴权与登录会话](../architecture/authentication.md#pat-调用契约)。

## 电子发票

个人侧栏的「开发票」进入 `/retail/invoices`，提示有附件且未确认下载的数量。管理侧栏的「发票管理」进入 `/platform/invoice-management`，提示待审数。默认开具增值税电子普通发票。财务人员在外部完成开票后回到控制台登记结果，邮箱仅作为选填联系信息。常用抬头由本人选择保存在当前浏览器，按账户分开，使用共享设备时建议用完后移除。

在系统设置的「支付网关 → Stripe」配置单张最低金额，默认 500 元。发票数据和 PDF 随个人站主库备份。

**个人站暂不支持充值退款。** 企业预付钱包的冲正和消费退款单独记账。 发票功能未接入退款接口，也不订阅或查询 Stripe 退款事件。若在平台外退款，开票额度不会自动扣减，财务应在开票前自行核对。

可开票金额为 `max(0, 本账户已核实的 Stripe 人民币实付 − 已开票 − 待审核)`。例如实付 2,000 元、已开票 500 元、待审 600 元，可再申请 900 元，撤回待审申请后可再申请 1,500 元。

只认正式支付凭证，赠额、人工补单、钱包到账额度和卡面价格不计入。部分历史充值可通过唯一匹配的到账日志或订单关联结算记录定位，再按客户和 Checkout 会话向 Stripe 核实实付金额。每次查询额度最多核查一页 100 条已完成的会话，最多等待 4 秒。缺少实付凭证的订单暂不计入。申请、撤回、退回均不改变钱包余额。

### 用户 API

发票接口只接受控制台登录会话，金额字段以人民币分为单位。列表支持 `p`、`page_size` 和 `status`，状态可取 `pending`、`issued`、`rejected` 或 `withdrawn`。传入 `unconfirmed` 可筛选有附件且未确认的已开票记录。

| 接口 | 行为 |
| --- | --- |
| `GET /retail/api/invoices/balance` | 返回实付、已开、待审、可用、单张最低金额和额度版本 `version` |
| `GET /retail/api/invoices` | 分页查询本人记录 |
| `POST /retail/api/invoices` | JSON 提交 `amount_cents`、`version`、`title_type`、`title`、`tax_id` 和 `email`。类型为 `individual`、`company` 或 `organization`，企业必须填税号。版本变化后须重新核对 |
| `POST /retail/api/invoices/:id/withdraw` | 撤回本人待审申请，立即释放额度 |
| `GET /retail/api/invoices/counts` | `unconfirmed` 为本人未确认数 |
| `GET /retail/api/invoices/:id/pdf` | 仅申请人可下载，不清除提醒 |
| `POST /retail/api/invoices/:id/confirm` | 浏览器发起下载后单独确认，可重复提交 |

### 管理 API

| 接口 | 行为 |
| --- | --- |
| `GET /platform/api/invoice-management` | 分页查询个人站记录，管理页默认筛选待审 |
| `GET /platform/api/invoice-management/counts` | `pending` 为个人站待审数 |
| `POST /platform/api/invoice-management/:id/issue` | 再次核算实付和开票额度，登记已开票。使用 multipart 表单，可附 `invoice_number`（8 位或 20 位数字，全局唯一）和 `pdf` |
| `POST /platform/api/invoice-management/:id/reject` | JSON 的 `reason` 必填，最多 500 个字符。退回后释放额度，申请人可带入原资料修改重提 |
| `POST /platform/api/invoice-management/:id/pdf` | 通过 multipart 的 `pdf` 字段为已开票记录补传附件。每笔限一份 PDF，最大 5 MiB，上传后不可替换 |
