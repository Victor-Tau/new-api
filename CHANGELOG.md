# New API 更新日志

这里记录本仓库对用户、API 调用方和运维人员有影响的变更。日期按 UTC 记录。点击版本号可查看与上一版的差异，首个版本链接到对应源码。

提交变更时请先写入「未发布」，发版前按[维护规则](./AGENTS.md#changelog)归档。

## [未发布](https://github.com/Victor-Tau/new-api/compare/v0.1.28...main)

- **部署变更** 环境变量样例移至 `deploy/.env.example`，systemd 服务样例移至 `deploy/new-api.service`，耗时测试脚本移至 `scripts/time_test.sh`。引用旧路径的部署脚本需同步修改。
- **修复** systemd 服务样例不再使用行尾注释，避免 `User`、`WorkingDirectory` 和启动参数解析错误。环境变量样例更正 `CHANNEL_UPDATE_FREQUENCY`（单位为分钟）和 `NODE_TYPE` 的说明，移除已失效的 `GEMINI_VISION_MAX_IMAGE_NUM`。
- **性能** 高并发时合并同一用户、同一渠道的用量更新，SQLite、MySQL 和 PostgreSQL 批量写入消费日志并逐笔保留明细。服务端仅在调试模式下打印完整消费参数。
- **修复** 看板写库期间可继续接收用量，同一小时存在重复统计行时不再重复累加。提交前失败的统计留待下次重试，提交结果不确定时记录错误，避免重复入账。
- **性能** 原生 OpenAI Chat 流式输出收到正文即可转发，减少重复解析和每条流的初始内存。对话客户端在等待响应头时断开，网关会取消对应的上游流式请求。钱包和令牌的单条额度更新减少数据库往返。
- **运维** 可按进程、用户和渠道限制对话并发，默认关闭。开启后可限制排队人数和等待时间，首次准入超限在预扣前返回 429 或 503。重试时若备用渠道已满，网关返回 503 并按失败流程退还预扣。管理员性能接口新增并发、写入队列、看板重试和数据库连接池统计。
- **性能** 同一钱包和令牌并发预扣或补扣时可合并写库，余额不足时逐笔判断。普通钱包请求在预扣令牌时一并检查有效订阅。SSE 转发遇到大行后释放临时缓冲区，减少长流常驻内存。
- **运维** 退款、余额提醒和令牌缓存调整各自限制并发，繁忙时提交方等待。正常关停会在已有超时内等待计费任务，管理员性能接口可查看等待次数和额度写入批次。
- **计费** 同步预扣在缓存命中时也检查数据库余额。令牌补扣和退款在写库成功后更新缓存。结算失败会保留错误与请求标识，防止同一会话重复扣款。
- **运维** 独立日志库可用 `LOG_SQL_MAX_OPEN_CONNS`、`LOG_SQL_MAX_IDLE_CONNS` 和 `LOG_SQL_MAX_LIFETIME` 分别设置连接池参数，未配置时继续继承主库设置。
- **计费** 文本请求使用钱包补扣时，普通令牌差额与钱包、用户用量在同一事务中结算。并发等待的多个账户可合并写入。
- **性能** 关闭心跳的原生 OpenAI Chat 流按帧读取和转发，慢客户端会更早向上游施加回压，减少每条流的协程和排队帧。
- **运维** 消费日志支持设置写入队列数和空闲时的合批等待目标，默认保持原有行为。

## [v0.1.28](https://github.com/Victor-Tau/new-api/compare/v0.1.27...v0.1.28) - 2026-12-21

- **升级前** 使用 Stripe 的站点请先核对未完成的充值和订阅订单。新订单按服务端创建的 Checkout Session ID 关联，旧订单的延迟回调无法自动匹配，需人工核对到账情况。
- **安全** 注册和找回密码邮件改为异步发送，公开响应不再区分邮箱是否已注册，注册验证码只能使用一次。个人用量统计按用户 ID 隔离，接口和日志隐藏内部网络错误详情，自定义页脚过滤不安全的 HTML。
- **计费** 渠道新增默认关闭的“无输出失败不扣费”选项。使用日志标明无输出失败，Claude 和 Bedrock 流式重试和计费依据实际送达的输出，低余额提醒依据结算后余额。
- **兼容性** 支持 GPT-6.3-Astra 参数、Gemini Helium 思考等级和 OpenAI 自定义工具转换。修复自定义渠道 Gemini 流式地址，扩展 Base64 格式支持，非法媒体输入返回 400。
- **任务插件** 支持只读查询、批量报告未找到的任务及供应商错误格式，可配置并发、挂起上限和空闲池。百炼新增 HappyWan，修复百炼模型映射和豆包参考图及草稿依赖，Vidu 优先返回带水印的视频地址。
- **控制台** API 密钥支持一键导入 AstrLink，修复价格同步分页并改进配置说明。
- **变更** 控制台、后端消息和模型元数据同步仅支持简体中文和英语。旧语言偏好中的中文变体回退到简体中文，其他已移除的语言回退到英语。调用模型元数据同步接口时，请将 `locale=ja` 改为 `en` 或 `zh`。

## [v0.1.27](https://github.com/Victor-Tau/new-api/compare/v0.1.26...v0.1.27) - 2026-12-16

- **改进** 日志列表、按令牌查询和导出接口为错误记录新增 `error_detail`，保留原有 `content` 和 `other`。使用日志页面与 CSV 导出显示具体错误代码，详情页分别展示响应状态、上游错误类型、未完成原因和流结束原因。历史记录可直接查看，无需迁移。

## [v0.1.26](https://github.com/Victor-Tau/new-api/compare/v0.1.25...v0.1.26) - 2026-12-12

- **新增** 月度消费排行榜 `GET /api/data/users/monthly-ranking` 的条目新增 `username_final` 字段，返回用户名的末字符；原有 `username_initial` 首字符字段保持不变。

## [v0.1.25](https://github.com/Victor-Tau/new-api/compare/v0.1.24...v0.1.25) - 2026-12-12

- **升级注意** 强制服务等级改为按渠道映射后的最终上游模型匹配。原先选择客户端别名的渠道，请在「请求与响应 → 强制服务等级」中改选对应的上游模型。映射到同一目标的所有别名共用加速规则，基础费用仍按用户请求的模型计算。
- **修复** 开启请求体透传后，渠道模型映射仍会生效。升级前请检查透传渠道中已有的映射，确认目标模型符合预期。
- **调整** 渠道模型列表决定用户可请求的名称。编辑或批量添加映射默认不再改动模型列表，管理员仍可主动选择同步。

## [v0.1.24](https://github.com/Victor-Tau/new-api/compare/v0.1.23...v0.1.24) - 2026-12-12

- **新增** 管理员可在「渠道管理 → 新建或编辑渠道 → 请求与响应 → 强制服务等级」中选择全部或指定模型，设置 `priority`、`fast` 或自定义等级，并选择免费加速或按模型规则收费。已有渠道配置会自动回显。

## [v0.1.23](https://github.com/Victor-Tau/new-api/compare/v0.1.22...v0.1.23) - 2026-12-12

- **新增** 渠道可通过 `settings.force_service_tier` 为全部或指定模型强制设置 `service_tier`。付费模式按模型已有表达式计费，免费模式免收加速费，基础费用照常结算。
- **新增** 各语言 README 均提供更新日志入口，可查阅历次变更和版本差异。

## [v0.1.22](https://github.com/Victor-Tau/new-api/compare/v0.1.21...v0.1.22) - 2026-12-11

- **新增** 登录用户可通过 `GET /api/data/users/monthly-ranking` 查询按北京时间统计的当月消费前十名。榜单返回名次、消费金额、VIP 等级和头像，用户名仅显示首字符。

## [v0.1.21](https://github.com/Victor-Tau/new-api/compare/v0.1.20...v0.1.21) - 2026-12-08

- **改进** 保存渠道时会检查模型映射的格式和循环引用。同步上游模型时会提示已失效的映射，待管理员确认后再移除别名。
- **修复** Responses 日志按实际发给上游的请求记录模型名称，便于排查别名和映射问题。

## [v0.1.20](https://github.com/Victor-Tau/new-api/compare/v0.1.19...v0.1.20) - 2026-12-08

- **新增** `GET /v1/codex/models` 提供 Codex 模型目录，只返回当前令牌有权使用的渠道模型。
- **新增** 可在 GitHub Actions 中手动构建 Linux amd64 服务端，下载二进制文件及 SHA-256 校验文件。

## [v0.1.19](https://github.com/Victor-Tau/new-api/compare/v0.1.18...v0.1.19) - 2026-12-05

- **修复** Stripe 充值报价与 Checkout 使用相同的单价和计算规则。充值金额达到免收门槛时即免收小额服务费。
- **新增** `GET /api/user/topup/info` 返回 `stripe_service_fee` 配置，`GET /api/status` 返回 Stripe 币种和对应单价。

## [v0.1.18](https://github.com/Victor-Tau/new-api/compare/v0.1.17...v0.1.18) - 2026-12-04

- **接口变更** 当所有可用分组都未配置请求的模型时，网关返回 HTTP 404。客户端可据此区分模型未配置和渠道暂时不可用。
- **安全** 密码重置邮件只发送到账号登记的邮箱。重置码只能使用一次，邮件发送失败时立即失效。
- **新增** 路由转换器支持将 OpenAI Responses 请求转换为 Anthropic Messages。
- **新增** 管理员可按渠道启用或停用提供商插件的路由，也可从火山引擎渠道获取上游模型列表。
- **新增** 模型广场支持按推荐顺序或用量排序。
- **修复** Claude 流式响应开始输出后，网关直接向客户端转发上游错误，避免切换渠道重试造成重复输出。Gemini 流式响应仅在结束块中发送 `finish_reason`。
- **修复** OpenAI 流式请求的首响时间以首次非空输出为准。
- **修复** 订阅用量超出上限时按上限结算，避免整笔结算失败。

## [v0.1.17](https://github.com/Victor-Tau/new-api/compare/v0.1.16...v0.1.17) - 2026-11-30

- **新增** 管理员可要求指定渠道的 Responses 请求使用 WebSocket。若匹配的渠道都启用了此限制，HTTP 请求会收到 `426 Upgrade Required`。

## [v0.1.16](https://github.com/Victor-Tau/new-api/compare/v0.1.15...v0.1.16) - 2026-11-29

- **修复** 错误日志补记未选到渠道、上游请求失败和流式传输中途失败等情况。

## [v0.1.15](https://github.com/Victor-Tau/new-api/compare/v0.1.14...v0.1.15) - 2026-11-27

- **修复** Stripe 支付回调支持精简格式的 Checkout 事件（thin events），避免遗漏充值到账通知。

## [v0.1.14](https://github.com/Victor-Tau/new-api/compare/v0.1.13...v0.1.14) - 2026-11-27

- **新增** 使用日志可识别 Codex 子代理请求，并显示请求的服务等级（`service_tier`）。

## [v0.1.13](https://github.com/Victor-Tau/new-api/compare/v0.1.12...v0.1.13) - 2026-11-26

- **新增** 管理员可配置 Stripe 小额充值服务费及免收门槛，用户在付款前可查看费用明细。

## [v0.1.12](https://github.com/Victor-Tau/new-api/compare/v0.1.11...v0.1.12) - 2026-11-25

- **安全** 易支付 RSA 回调会校验商户 ID。已删除用户的 API 密钥请求返回 HTTP 401。模型广场不再展示私有分组。
- **新增** 管理员可调整用户的 VIP 成长值，也可批量更新已安装的市场插件。
- **修复** 私有渠道的任务媒体可以正常下载。进度达到 100% 但尚未结束的任务会继续轮询。
- **修复** 改进 Gemini 4 思考等级匹配和缓存令牌用量报告，补齐 GPT-6.2 Astra 和 Sol 的聊天参数兼容处理。

## [v0.1.11](https://github.com/Victor-Tau/new-api/compare/v0.1.10...v0.1.11) - 2026-11-22

- **修复** 删除受邀用户时同步取消尚未发放的邀请奖励。
- **改进** 系统邮件统一采用注册邮件的版式。

## [v0.1.10](https://github.com/Victor-Tau/new-api/compare/v0.1.9...v0.1.10) - 2026-11-21

- **新增** 推荐收益明细统一展示邀请奖励、充值返利和兑换码返利，并标明收益类型和返利依据。

## [v0.1.9](https://github.com/Victor-Tau/new-api/compare/v0.1.8...v0.1.9) - 2026-11-21

- **移除** 邀请奖励和推荐返利改为按计划自动到账，移除手动划转接口 `POST /api/user/aff_transfer`。接入方应停止调用该接口。
- **新增** `GET /api/user/referral/rebates` 返回到账倒计时 `remaining_seconds`。判断是否已到账请使用 `credited_at > 0`。

## [v0.1.8](https://github.com/Victor-Tau/new-api/compare/v0.1.7...v0.1.8) - 2026-11-21

- **新增** 受邀用户完成付费充值后，符合条件的邀请人可获得返利，并在钱包中查看明细。

## [v0.1.7](https://github.com/Victor-Tau/new-api/compare/v0.1.6...v0.1.7) - 2026-11-21

- **新增** 日志标记 Codex 和 Claude 的上下文压缩请求，便于与普通对话区分。

## [v0.1.6](https://github.com/Victor-Tau/new-api/compare/v0.1.5...v0.1.6) - 2026-11-21

- **修复** 透传模式下的请求日志保留推理强度（`reasoning_effort`）。

## [v0.1.5](https://github.com/Victor-Tau/new-api/compare/v0.1.4...v0.1.5) - 2026-11-21

- **修复** Responses WebSocket 正确转发中断指令，客户端可在同一连接上继续发起请求。

## [v0.1.4](https://github.com/Victor-Tau/new-api/compare/v0.1.3...v0.1.4) - 2026-11-20

- **变更** 使用日志和错误日志始终记录客户端 IP，模型路由详情仅管理员可见。
- **修复** 客户端可以在同一条 Responses WebSocket 连接上切换兼容模型。

## [v0.1.3](https://github.com/Victor-Tau/new-api/compare/v0.1.2...v0.1.3) - 2026-11-18

- **改进** 邮箱验证码采用字母和数字组合，支持直接粘贴。邮件插图随邮件一同发送。

## [v0.1.2](https://github.com/Victor-Tau/new-api/compare/v0.1.1...v0.1.2) - 2026-11-18

- **新增** 注册邮箱域名白名单支持通配符。注册和密码重置邮件采用新的 HTML 模板。

## [v0.1.1](https://github.com/Victor-Tau/new-api/compare/v0.1.0...v0.1.1) - 2026-11-18

- **部署变更** 服务端仅发布 Linux amd64 版本，并提供 SHA-256 校验文件。
- **修复** 用户加入邮箱优惠分组后保留原有 VIP 等级。

## [v0.1.0](https://github.com/Victor-Tau/new-api/tree/v0.1.0) - 2026-11-18

- **新增** VIP 会员等级、滚动成长值和已验证邮箱优惠，管理员可配置会员规则。
- **新增** 用户可设置 Pebble 头像，`GET /api/user/self` 返回账号创建时间 `created_at`。
