# 文档导航

本目录存放 New API 的架构、部署和使用文档。新增、移动或删除文档时，请同步更新本页。

本仓库是 [QuantumNous/new-api](https://github.com/QuantumNous/new-api) 的二开版本。上游通用功能的完整教程见[官方文档](https://docs.newapi.ai/en/docs)，这里只收录随代码维护的内容。文档与代码不一致时，以代码为准。

新问题请登记到[待解决清单](../issue.md)。已验收的问题、验证记录和对应版本见[已解决问题归档](./issues.md)。

## 架构

| 文档 | 内容 |
| --- | --- |
| [系统架构](./architecture/overview.md) | 模块职责、请求链路、后台任务、内嵌资源 |
| [企业多租户与模型分组](./architecture/enterprise-multi-tenancy.md) | 站点路径、权限边界、合同价格、共享预付和验收案例 |
| [中转计时与性能排查](./architecture/relay-performance.md) | 首字与首事件、分段耗时、排队和回压排查 |
| [定制特性](./architecture/fork-features.md) | 相对上游新增或改变的功能、接口、配置项和代码位置 |
| [用户鉴权与登录会话](./architecture/authentication.md) | Access Token、Refresh Cookie、PAT、二次验证、可信代理 |

## 部署

| 文档 | 内容 |
| --- | --- |
| [部署指南](./deployment/deployment.md) | 四服务全新安装、站点代理、备份恢复和版本发布 |
| [本地开发与持续集成](./deployment/local-development.md) | 本地编译与测试、GitHub Actions 多库验证、发布与产物校验 |
| [环境变量](./deployment/environment-variables.md) | 服务端配置、默认值和生效条件 |
| [宝塔面板部署](./deployment/bt-panel.md) | 使用宝塔终端安装四服务，配置三个 HTTPS 站点 |

## 使用指南

| 文档 | 内容 |
| --- | --- |
| [API 接入](./guides/api-endpoints.md) | 客户端接入方式和可用端点 |
| [电子发票](./guides/api-endpoints.md#电子发票) | 可开票金额、充值退款限制、申请与审核、PDF 下载确认 |
| [渠道额外设置](./guides/channel-settings.md) | 渠道 `setting` 与 `settings` 字段说明 |

OpenAPI 描述文件：[管理接口](./openapi/api.json)、[模型接口](./openapi/relay.json)。

## 模块文档

以下文档与代码放在一起维护：

| 文档 | 内容 |
| --- | --- |
| [pluginkit/README.md](../pluginkit/README.md) | 任务插件概览 |
| [pluginkit/v1.md](../pluginkit/v1.md) | 插件 API v1 参考，配套 [JSON Schema](../pluginkit/v1.schema.json) 和 [TypeScript 声明](../pluginkit/v1.d.ts) |
| [relaykit/README.md](../relaykit/README.md) | 协议 DTO 与转换模块 |
| [cpr-transfer/README.md](../cpr-transfer/README.md) | 类型 65 独立网关运行、配置与资源限制 |
| [tokenkit/README.md](../tokenkit/README.md) | Token 计数与估算模块 |
| [pkg/billingexpr/expr.md](../pkg/billingexpr/expr.md) | 计费表达式 |
| [前端计费表达式](../web/src/features/pricing/lib/billing-expression/README.md) | 前端对计费表达式的解析与编辑 |
| [前端数据表格](../web/src/components/data-table/README.md) | 数据表格组件 |
| [constant/README.md](../constant/README.md) | 常量包约定 |
| [electron/README.md](../electron/README.md) | 桌面端开发与打包 |
| [scripts/README.md](../scripts/README.md) | 四服务安装、发布、上游耗时测量和中转负载测试 |

## 协作与治理

[AGENTS.md](../AGENTS.md)（开发规范）、[文档与决策笔记](../.agents/rules/documentation.md)、[web/AGENTS.md](../web/AGENTS.md)（前端规范）、[CHANGELOG.md](../CHANGELOG.md)（更新日志）。

## 归档

[历史文件说明](./archive/README.md)列出旧版 SQL 和图片。1.0.0 只接受全新空库。旧环境的备份和切换见[部署指南](./deployment/deployment.md#从旧版迁移)。

## 控制台截图

截图中的账号、渠道、用量和费用均为模拟数据。

| 数据看板 | 插件市场 |
| --- | --- |
| ![数据看板](./images/screenshots/dashboard.zh-CN.jpg) | ![插件市场](./images/screenshots/plugin-marketplace.zh-CN.jpg) |
| **模型广场** | **使用日志** |
| ![模型广场](./images/screenshots/models.zh-CN.jpg) | ![使用日志](./images/screenshots/usage-logs.zh-CN.jpg) |
