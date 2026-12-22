# 清理报告

分支：`chore/cleanup-structure-and-docs`，基于 `cc6cda9af`（v0.1.28）。本轮没有修改 Go、前端、Dockerfile、makefile 和 CI 文件。

## 提交

| 提交 | 内容 |
| --- | --- |
| `docs: remove translation glossary and its reference` | 提交开工前工作区已有的删除，并修复引用 |
| `chore: clean up root directory and organize scripts/configs` | 根目录、脚本和配置样例 |
| `docs: restructure, deduplicate, and verify documentation` | 文档重构与校正 |
| `docs: add CLAUDE.md for repository maintenance` | AI 协作规范 |
| `docs: add cleanup report` | 本报告 |

## 目录变化

未列出的目录没有变化。

```text
清理前                               清理后
.env.example                         deploy/.env.example
new-api.service                      deploy/new-api.service
bin/                                 scripts/、docs/archive/sql/
assets/screenshots/                  docs/images/screenshots/
docs/                                docs/
├── authentication.md                ├── README.md
├── channel/                         ├── architecture/
├── installation/                    ├── deployment/
├── plugin-api/                      ├── guides/
├── ionet-client.md                  ├── archive/
├── translation-glossary.md          ├── images/
├── images/                          └── openapi/
└── openapi/
                                     CLAUDE.md
```

## 删除的文件

| 文件 | 理由 |
| --- | --- |
| `docs/translation-glossary.md` | 清理开始前，工作区中已删除但未提交 |
| `docs/plugin-api/README.md` | 只有指向 `pluginkit/` 的跳转，内容并入 `docs/README.md` |

仓库中没有被 Git 跟踪的日志、备份或系统垃圾文件。空文件 `VERSION` 被构建流程读写，予以保留。

## 移动与归档

| 旧路径 | 新路径 | 处理 |
| --- | --- | --- |
| `.env.example` | `deploy/.env.example` | 移动，校正注释 |
| `new-api.service` | `deploy/new-api.service` | 移动，修复格式 |
| `bin/time_test.sh` | `scripts/time_test.sh` | 移动，添加可执行权限 |
| `assets/screenshots/*` | `docs/images/screenshots/*` | 移动 |
| `docs/authentication.md` | `docs/architecture/authentication.md` | 移动，校正 |
| `docs/installation/BT.md` | `docs/deployment/bt-panel.md` | 移动，校正 |
| `docs/channel/other_setting.md` | `docs/guides/channel-settings.md` | 移动，按代码补全 |
| README 中的部署、配置和开发章节 | `docs/deployment/`、`docs/guides/` | 合并 |
| `docs/ionet-client.md` | `docs/archive/ionet-client.md` | 归档 |
| `docs/images/ucloud.png` | `docs/archive/images/ucloud.png` | 归档 |
| `bin/migration_v0.2-v0.3.sql` | `docs/archive/sql/migration_v0.2-v0.3.sql` | 归档 |
| `bin/migration_v0.3-v0.4.sql` | `docs/archive/sql/migration_v0.3-v0.4.sql` | 归档 |

`docker-compose.dev.yml` 和 `Dockerfile.dev` 留在根目录：Compose 默认用文件所在目录命名项目，移动后现有开发数据卷不会再被使用。各模块内的 README 与代码一起维护，也留在原位。

## 文档与代码不一致的修复

| 位置 | 原内容 | 代码实际行为 |
| --- | --- | --- |
| `.env.example` | `CHANNEL_UPDATE_FREQUENCY` 单位为秒 | 单位为分钟 |
| `.env.example` | `NODE_TYPE=master` 表示主节点 | 只识别 `slave`，其他值都是主节点 |
| `.env.example` | `GEMINI_VISION_MAX_IMAGE_NUM` | 代码不读取，已移除 |
| `new-api.service` | 使用行尾注释 | systemd 不支持，注释会成为用户名、路径和参数的一部分 |
| `docker-compose.yml` | `STREAMING_TIMEOUT` 默认 120 秒 | 默认 300 秒 |
| `docker-compose.yml` | 按行号说明如何切换 MySQL | 行号已失效，改为按名称说明 |
| README、宝塔教程 | 使用 `calciumion/new-api` 镜像即可 | 按上游镜像处理：不含本仓库定制特性，文档改为从源码构建 |
| 宝塔教程 | 使用 Redis 时必须设置 `CRYPTO_SECRET` | 默认与 `SESSION_SECRET` 相同 |
| 鉴权文档 | 未启用 2FA 时，首次注册 Passkey 不需要 Proof；finish 需携带请求头 | begin 始终需要 Proof；finish 校验已保存的授权 |
| 鉴权文档 | 只列出部分 Proof scope | 补全 2FA、密码、绑定、注销、PAT 和返利相关 scope，并注明只能使用一次 |
| 渠道设置文档 | 只有 3 个设置项 | 补全 `setting` 的全部键和 `settings` 的常用键 |
| `constant/README.md` | 文件清单过时；只允许引用标准库 | 更新清单；代码已引用 `relaykit/types` |
| `electron/README.md` | 开发模式使用 `../data/new-api.db`；源码构建为 TODO | 开发模式使用自行启动的后端；补充构建步骤 |
| `pkg/billingexpr/expr.md` | 引用 6 个已不存在的 `.jsx` 文件 | 更新为现有前端文件 |
| `pluginkit/README.md` | 锚点 `#generic-task-management-api` 不存在 | 指向现有章节 |

## 校验结果

| 检查 | 结果 |
| --- | --- |
| `go vet ./...`、`go build ./...`（根模块、`relaykit`、`tokenkit`、`pluginkit`） | 清理前后均通过 |
| Go 测试（4 个模块） | 仅 `router` 包 1 个测试失败，清理前相同，见下文第 3 项 |
| 前端类型检查、生产构建 | 通过 |
| 前端测试 | **未完成**。分两片运行：第 1 片 1382 个通过、1 个失败、26 个跳过，另有 1 个测试文件整体失败；第 2 片按要求中途停止。失败项见下文第 9 项 |
| `Dockerfile`、`Dockerfile.dev` 的 `COPY`/`ADD` 源路径 | 全部存在 |
| Compose 和 workflow 的 YAML 语法 | 通过 |
| `deploy/new-api.service` | `systemd-analyze verify` 未报告该文件的问题 |
| Markdown 相对链接和锚点 | 没有死链 |
| 环境变量文档 | 与代码读取的变量双向核对，无遗漏 |

使用 Go 1.26.12 和 Bun 1.5.0（CI 使用 Bun 1.4.4）。本机没有 `make`，也没有 Docker 权限，因此 Go 测试按 `makefile` 的 `test` 目标直接执行，没有实际构建镜像。

## 需要人工确认

1. **术语表**：如果 `docs/translation-glossary.md` 是误删，执行 `git revert` 回退第一个提交即可恢复。
2. **归档文件**：确认 `docs/archive/` 中的文件无用后可以删除。两个 SQL 文件不要在当前数据库上执行。
3. **原有测试失败**：`router` 包的 `TestPublicEmailDeliveryRequiresEnabledFlowAndTurnstile` 有 7 个子用例失败，清理前后相同。断言内容是“被拒绝的请求不能覆盖已有验证码”，涉及注册邮件安全，应单独排查。
4. **镜像发布目标**：`docker-build.yml` 和 `docker-image-branch.yml` 仍推送到上游的 `calciumion/new-api`。请确认本仓库是否需要自己的镜像地址。
5. **无效变量**：`GEMINI_SAFETY_SETTING` 会被读取，但没有代码使用。请决定删除还是接入。
6. **Electron 数据目录**：原文写的 `New API` 与 `package.json` 中的名称不符，但未在桌面端实测，文档改为以启动时打印的路径为准。
7. **合并上游**：`.env.example`、`new-api.service`、`bin/` 和 `docs/` 的移动，以及 README 的重写，会增加下次合并上游时的冲突。
8. **外部引用**：`docs/plugin-api/`、`.env.example` 等旧路径如果被仓库外的脚本或网页引用，需要同步修改。
9. **前端测试失败**：`scripts/oxlint/__tests__/intl-locale.test.ts` 整体失败，`plugin-changelog-panel.test.tsx` 有 1 个用例失败。本分支没有修改 `web/`，但清理前没有跑完前端测试，无法确认是否为原有失败。请在 CI 或本机重跑前端测试。
