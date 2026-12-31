# Agent Note: 以进程限定站点写入和配置生效范围

Status: implemented

## Problem

原网关已经[按原始路径确定站点](./2026-12-29-site-boundaries.md)，但平台管理、支付回调和企业结算仍共享数据库凭据、内存状态和后台任务。仅更换 HTTP 路径不能阻止后台写错库。若把完整渠道和选项复制给客户服务，又会把上游密钥和其他站点的安全配置一并下发。

## Decision

[启动入口](../../../../internal/siteapp/run.go)在读取数据库之前确定唯一业务域。[迁移程序](./2026-12-30-domain-migration.md)设置数据库归属。存量模型使用进程内唯一的 DB 与 LOG_DB，运行服务不读取迁移连接。个人站负责成长、订阅、支付，企业站负责资料引用和账务日志补投。各自管理会话和用量回执。单一写入者通过 PostgreSQL 会话锁互斥。无关域不启动这些写入任务。

[路由](../../../../router/domain.go)在现有站点访问规则之前核对所属服务、方法、模板。内置页面只挂在平台。客户页面从[本站接口](../../../../web/src/lib/customer-site.ts)取得登记结果，确认路径后加载应用。[管理命令](./2026-12-30-management-commands.md)经[操作清单](../../../../internal/management/management.go)授权后在原站执行。高风险命令先验证一次性操作凭据，原站按操作号和请求内容去重。平台保留操作审计，不缓存客户列表。旧管理员客户凭据不进入新平台。[用户测试 Demo](./2026-12-31-user-demo.md)单独验证客户账号，使用客户权限访问原站。

[服务间调用](../../../../internal/mesh/mesh.go)使用独立 CA、双向 TLS 和证书中的服务 URI。短时授权绑定调用方、目标、操作路径和请求摘要，在一次进程生命周期内拒绝重复使用。业务幂等依赖持久回执，网络重送时重新签发授权。平台[系统架构图](../feature/2026-12-30-service-map.md)统计各进程发出的内部调用。微服务认证依据为 [ASVS 5.0.0](https://asvs.owasp.org/) 和 [OWASP 微服务指南](https://cheatsheetseries.owasp.org/cheatsheets/Microservices_Security_Cheat_Sheet.html)。浏览器仍遵循[登录挑战事务](./2026-09-06-login-challenge-transaction.md)，每个进程只接受一个显式 HTTPS 来源。

[发布程序](../../../../internal/publication/platform.go)把渠道、模型组和选定设置视为草稿。管理员确认预览版本及摘要后，平台在一个事务中创建版本和三份待发事件。企业站取得模型组与计价变体摘要，原始地址只发给[模型服务](./2026-12-30-shared-relay.md)。变体摘要保留旧版对空值的区分，避免分库导致已锁价的合同丢失匹配。各实例只接收递增的完整版本。同版本同摘要可重复确认。回退只重新发布[兼容当前格式](./2026-12-31-remove-plugins.md)的历史内容，版本号递增。并发发布由唯一版本约束仲裁。

### 运行参数和服务身份

[服务配置入口](../../../../controller/service_configuration.go)只接受平台超级管理员的浏览器会话。操作复用[管理验证](./2026-12-30-management-commands.md)，目标服务、渠道、动作、版本和新值都在一次性验证绑定的原始正文中。内部请求仅允许平台发送，接收方逐次复核身份、目标角色、操作和字段。公开状态只包含允许展示的值。审计只记录目标、操作、渠道和结果。依据见 [ASVS 5.0.0](https://asvs.owasp.org/)、[再次验证](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[会话日志](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[单次授权](https://cheatsheetseries.owasp.org/cheatsheets/Transaction_Authorization_Cheat_Sheet.html)和[秘密管理](https://cheatsheetseries.owasp.org/cheatsheets/Secrets_Management_Cheat_Sheet.html)。

[可配置项](../../../../internal/serviceconfig/catalog.go)由服务端按角色登记。引导服务身份、数据归属、内部信任链和挂载路径由安装环境绑定。应用无权通过设置页变更这些约束。普通站点设置先读数据库、再读本站文件，最后应用托管值，接管期间拒绝对同一键的普通写入。类型 65 可由平台和模型服务分别接管[整份传输清单](../../../../internal/cprtransfer/managed.go)，必须提供独立证书内容。浏览器不能指定文件路径。离线网关更新也只加载已生效清单。

[重启流程](../../../../internal/serviceconfig/runtime.go)按版本保存增量，空值表示撤销覆盖。待应用配置在独立的持久目录中使用随机密钥和 AES-GCM 存放。文件名与所属服务参与认证。同目录原子替换并同步目录。用户确认后服务先停止接收请求、排空并关闭资源，Linux 使用原始参数和环境重新执行同一程序。读取候选之前先持久化失败标记。完成监听绑定及就绪检查后才确认新版本。若候选启动失败，下次启动会加载之前的版本。该过程只切换当前服务的运行参数。[四服务代码更新](./2026-12-31-stack-update.md)仍由宿主协调器执行。

## Alternatives considered

- 单进程内按请求切换全局连接能复用多数控制器。异步退款、清理和定时任务可能在请求结束后执行，无法安全共享可变的数据库选择。
- 每次请求向平台索取配置容易同步变更。平台停机时会同时中断两站已有业务。独立快照将故障影响限制在过期配置和未确认的变更。
- 使用现有 Redis 可保留缓存命中率。存量缓存项并非全部含站点及权限版本，独立进程暂时禁用 Redis、渠道内存缓存与批量记账。

- 让后台直接修改 Compose 文件并调用 Docker 可以统一配置和重启，但需要让公开服务持有宿主管理权限，且不同站点的数据库凭据会落在一起。由每个服务在本域执行并返回状态可以保留权限隔离。
- 在线改写全局变量能省去重启。已有连接池、会话及任务在初始化时读取配置，直接改值无法保证这些消费者同时切换。

## Consequences

入口沿用相同的模块和业务代码。分域运行须为每个服务独立配置凭据、磁盘和网络。1.0.0 采用全新空库，拒绝旧数据库。[请求日志](./2026-12-30-platform-request-logs.md)按原站权限归并，平台仅保存访问审计。平台离线时快照最长使用至发布后 24 小时。版本不一致会拒绝模型执行。实例必须监控配置到期、待确认记录和磁盘空间。

本机状态目录和解密密钥须独立于应用镜像并一同保护。磁盘加密不能保护已被接管的服务进程。保存普通配置期间仍按旧参数服务，重启期间有短暂停机。若部署环境阻止重新执行或旧配置本身失效，须由进程管理器恢复。外部代理、证书签发与数据库迁移须由运维完成。

## Verification

[服务配置测试](../../../../internal/serviceconfig/runtime_test.go)覆盖跨域字段、明文遮蔽、版本冲突、失败恢复及重启后生效。[单次验证测试](../../../../service/auth_token_test.go)核对非超级管理员、改值、过期和重放。[维护页](../../../../web/src/features/system-settings/maintenance/__tests__/service-configuration.test.tsx)核对密钥不回填、服务切换、失败提示和取消。

[路由测试](../../../../router/site_test.go)核对三站页面、无前缀请求、中文路径和管理 API。[内网测试](../../../../internal/mesh/mesh_test.go)核对受众、路径、过期、重放及正文。[配置测试](../../../../internal/publication/publication_test.go)验证越权字段、冲突、迟到版本、回退和独立入库。[联调](../../../../router/shared_relay_test.go)使用隔离的 PostgreSQL 和模拟上游。[进程测试](../../../../internal/siteapp/process_test.go)启动四个真实进程，先在执行端离线时创建企业、校验命令重送和两站隔离，再验证恢复投递和四进程重启。使用[数据库矩阵](../../../../.github/workflows/ci.yml)中的四个隔离库，编译命令后运行 `TEST_DOMAIN_BIN_DIR=/绝对路径/命令目录 go test -count=1 -run '^TestDomainProcesses$' ./internal/siteapp`。本地 PostgreSQL 18.7 通过。部署步骤及渠道配置见[分域运行配置](../../../../docs/deployment/environment-variables.md#分域运行)。生产网络授权、容量、实际支付通知和整批恢复需要在目标环境演练。
