# cpr-transfer

这是独立的 Linux Rust 服务。只依赖本目录，不链接 CPR 或 New API。它把通过双向 TLS 校验的私有帧还原为普通 HTTP 请求或原生 WebSocket 消息，模型执行、用户授权和结算仍归原业务层处理。

## 隔离验证

使用支持 Rust 2024 的稳定工具链、C 编译器和 OpenSSL 命令行。在本地 Linux 的本目录执行 `cargo test --locked`。要复现 [CI](../.github/workflows/ci.yml) 的两核限制，可按以下示例将进程绑定到 CPU 0 和 1。

```sh
taskset -c 0,1 bash -euc '
  grep -Ex "Cpus_allowed_list:[[:space:]]*0-1" /proc/self/status
  export CARGO_BUILD_JOBS=2
  cargo test --locked
'
```

`tests/isolated.rs` 仅使用回环地址。测试生成临时 CA、服务证书和两张同 CA 的客户端证书，通过真实子进程检查证书绑定、目标检查、正文、并发防重、回源中断、响应头前取消、SSE 心跳后取消、重启和 WSS。退出时停止子进程并删除测试目录。`tests/vectors.json` 是共享的五个协议向量，单元测试另覆盖损坏、尾随帧、越界和缓存状态。

## 独立运行

配置见 [transfer.json](deploy/transfer.json)。只在隔离运行器准备专用凭据和合成 CPR。构建验证用进程后，按如下方式启动。

```sh
taskset -c 0,1 target/debug/cpr-transfer --config deploy/transfer.json
```

若验证流程只执行了单元测试，可在同一隔离环境执行 `taskset -c 0,1 cargo build --locked -j 2`。不需要其他项目的源码或环境变量。不要把私钥放入代码目录。示例 [systemd 单元](deploy/cpr-transfer.service) 适用于专用测试机，默认仅允许回环网络。进程以非特权账号运行，限制 CPU、内存、交换空间及核心转储。在使用前核实目标主机支持所列 cgroup 和网络限制。

| 配置 | 含义 |
| --- | --- |
| `listen` | 仅允许带端口的回环、私网或 CGNAT 地址，拒绝通配监听 |
| `transfer_host` | 必须与客户端 URL 的 authority 完全一致。若 URL 显式指定端口，此处也要带端口。域名须与 TLS SNI 一致 |
| `client_ca`、`allowed_peer_cert` | PEM 格式的客户端专用 CA 和单个授权客户端叶证书。先验证信任链，再核对叶证书字节 |
| `server_cert`、`server_key` | TLS 服务证书链和私钥。客户端应单独校验服务端 CA 和域名 |
| `origin` | 固定 `http://` 加回环 IP 和端口。禁止域名、用户信息、路径和查询。只在可信的独立命名空间内使用此本机明文段 |
| `origin_host` | 标准 CPR 业务请求的 Host。无法改变实际拨号目标 |
| `max_raw_mib` | 私有 HTTP 和 WebSocket create 单次原文上限，整数 1–64，默认 24，建议 32。网关通过 `max_raw_bytes` 声明接收能力，取发送端与接收端的较小值 |
| `snapshot_bytes` | 默认 0，表示关闭。仅在得到完整正文留存授权后设置，最大 128 MiB。队列中同一 CPR 凭据的快照合计上限 48 MiB |
| `snapshot_ttl_ms` | 默认和上限均为 60000。自然过期时禁止引用，每 250 ms 清理，复原后保留总时长最多约 120 秒 |
| `chat`、`multi_copy`、`moved_images`、`private_ws` | 独立开关，默认均关闭。Go 端另有同步 Responses、Chat JSON、Chat SSE、移动图片等放量开关 |

配置缺失、含未知字段、证书不可读或监听失败都会停止启动。证书轮换应先更新信任，再排空旧进程并替换叶证书和固定身份。服务每次启动生成新 epoch，旧快照和旧事务不再可用。不要在同一 profile 后轮询多个实例。

## 远程管理

[远程 Rust 网关管理](../docs/deployment/deployment.md#远程-rust-网关)使用专用 systemd 用户服务 `new-api-cpr.service`。用户管理器为服务创建私有的 `RuntimeDirectory=new-api-cpr`。在该模式下，进程初始化配置、TLS 和监听器后，每两秒将进程号和十五项聚合指标原子写入运行目录的 `status-v2`，另将同一份采样的原十三项指标写入 `status`，兼容旧版管理端。启动、清缓存、排空和停止事件与部署结果写入专用工作目录下的 `events` 文件。运行事件只含时间与固定事件名。控制台只接受当前主进程的指标，旧进程的样本不参与展示。独立运行不需要该目录，双向 TLS 的探针入口保持不变。

托管服务还会读取工作目录下可选的 `transport.json`。仅支持 `allow_cache`、`max_raw_mib`、`max_cache_mib`、`ttl_seconds`、`multi_copy`、`moved_images`、`chat` 和 `private_ws`。旧配置缺少 `max_raw_mib` 时沿用 24 MiB。未知字段、缺少其他字段及超出容量和时长范围的配置均会拒绝启动。保存新设置前请先升级网关，旧程序不识别新增字段。进程代次用来核对 SSH 与 mTLS 目标，配置更新后再次回读能力。清理快照收到 SIGUSR1 后写入完成标记。

管理接口按 [OWASP ASVS 5.0.0 的 1.2.5](https://owasp.org/www-project-application-security-verification-standard/) 限定命令及参数，参考[敏感操作授权指南](https://cheatsheetseries.owasp.org/cheatsheets/Transaction_Authorization_Cheat_Sheet.html)将一次性验证绑定到操作、服务器别名、替换目标、传输设置和相应的程序摘要。SSH 仅使用公钥，启用 [BatchMode 和严格主机校验](https://man.openbsd.org/ssh_config.5)，仅读取专用目录中的主机清单、已核对的主机公钥和指定密钥。

## 传输与恢复

- 仅 TLS 1.3。HTTP/2 使用 ALPN `h2`。`GET /transfer/v1/capabilities` 显示 epoch、路由、编码、限额和能力。`GET /livez`、`/readyz`、`/metrics` 使用相同的双向认证，均不回源。就绪仅表示本机接收器可用。聚合指标不含凭据、摘要、快照标识或提示词。
- `POST /transfer/v1/responses` 固定转向 `/v1/responses`。`POST /transfer/v1/alpha/search` 固定转向 `/v1/alpha/search`，仅接收未压缩的 FULL + NO_STORE。开启 Chat 后 `POST /transfer/v1/chat/completions` 固定转向 `/v1/chat/completions`。必须提供 Bearer、`Accept-Encoding: identity`、准确长度、`Content-Type: application/vnd.newapi.cpr-transfer.v1` 和 `X-CPRT-Origin-Content-Type: application/json`。
- 148 字节大端 CPR1 头后跟 identity 或单帧 Zstd 字面量。正文上限由 `max_raw_mib` 控制，压后至多 16 MiB，窗口至多 8 MiB。第一个复制段写在帧头，额外最多三段由 `X-CPRT-Copies` 传递，各段为十进制 `offset,count,head`，段间用分号分隔。head 是从解码后字面量开头起算的绝对位置，必须非递减。逐段复原后校验长度和整包 SHA-256，通过后才能回源。
- 单进程独占一个授权对端和一个固定目标。事务按 tx 登记，补全额外核对 scope、业务路径、凭据、业务头、原文长度、摘要和原期限。只有初次合法 DELTA 的基线缺失才进入 NEED_FULL 并返回空 409 和 `miss_not_sent`。相同事务只能领取一次 FULL 补全。普通 409、连接中断和未知交付均不能重放。防重范围止于该进程 epoch 和事务期限。
- 每个 HTTP/2 连接最多 16 流，默认最多三条连接、两个收包任务、一个解码任务。CPU 任务在分块边界检查取消。JSON 和 SSE 按下游拉取透传，丢弃逐跳头、私有前缀及 trailer。禁止跟随重定向和连接池重试。NO_STORE 忽略快照路径，仍保留到期前防重所需的事务元数据。
- 私有 WSS 使用单独的 ALPN `http/1.1`，路径 `/transfer/v1/ws`，每条连接独占一条原生 CPR 连接。默认最多两条并发会话，每条会话串行处理 create，和 HTTP 共用单个解码许可，独立于两个 HTTP 收包名额。二进制 create 经校验后还原为文本。文本控制事件和原生响应保持原样，Ping/Pong 在各自链路处理。连接关闭时透传关闭码，不重连或迁移 create。
- 未启用缓存或对端未声明 `ws_delta` 时仍使用 FULL + NO_STORE。启用后，WS 只允许引用本连接内相同凭据和作用域的快照。Go 端按模型保留摘要，可匹配请求中的历史、工具输出和移动的图片。多片段模式将 `X-CPRT-Copies` 的同格式字节放在帧头与字面量之间，帧头下标 7 的单字节表示表长。
- 允许缓存的 create 以本跳 40 字节 Pong 确认。前 4 字节为 `CPA1` 或 `CPM1`，随后依次是 16 字节事务 ID、16 字节快照 ID 和 4 字节大端毫秒有效期。前者确认解码，未保存时 ID 和时长都为零。后者表示未回源，携带缺失的基线 ID 和零时长。只有当前 DELTA 收到事务和基线完全匹配的 MISS，且授权、时限和索引租约仍有效，才能补全一次。控制帧不参与模型计时或计费。
- 网关统计按进程累计。命中率按成功恢复的 DELTA 数除以 DELTA 查找次数计算，查找次数包括基线缺失。完整传输次数包含补全。节省量为已还原正文总字节减去校验通过的私有帧总字节，含缺失基线的首次帧，负值按零展示，不计 HTTP 头、WebSocket 控制消息或 TLS 开销。
- SIGUSR1 清空已有快照并阻止清空前的候选再次发布。正在复原的任务可能持有不可变引用直到退出。撤权时先停止发送缓存请求，再清理并排空。SIGTERM、SIGINT 停止新连接，对 HTTP/2 发起优雅关闭，最多等待 115 秒。释放引用无法保证物理擦除。

## 身份与边界

参考 [OWASP ASVS 5.0.0 V12](https://github.com/OWASP/ASVS/blob/v5.0.0/5.0/en/0x21-V12-Secure-Communication.md) 12.1.1–12.1.3、12.3.4、12.3.5，以及 [认证](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[会话管理](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[双向 TLS](https://cheatsheetseries.owasp.org/cheatsheets/Transport_Layer_Security_Cheat_Sheet.html) 和 [WebSocket 安全](https://cheatsheetseries.owasp.org/cheatsheets/WebSocket_Security_Cheat_Sheet.html) 指南。服务没有浏览器登录、Cookie 会话、跨站入口或外部凭据管理接口。仅 Rust 到同一可信回环命名空间的 CPR 段使用明文，不能将该部署视为所有内部链路均已加密或已通过完整 ASVS 认证。

## 容量与排障

新参数只写入只读运行配置。修改后排空并重启。旧网关严格拒绝未知字段，混用版本时可省略三项。

| 字段 | 默认 | 约束 |
| --- | ---: | --- |
| `ws_sessions` | 2 | 1–4。正在回源的握手和空闲已升级会话都持有名额 |
| `h2_connections` | 3 | 2–4。默认在 Go 端两条池连接之外再留一条探针连接 |
| `connections` | 9 | 至少为上述两项之和加 2，最大 16。默认余下四个名额供握手、拒绝响应和短连接使用 |

总连接达到上限时暂停 accept，等待已有连接释放。极端拥塞仍可能导致超时。切勿把超时当作容量拒绝。

通过 mTLS、路径、授权头和 WebSocket 校验后才尝试占用名额。满载时不连接业务端，返回空的 HTTP/1.1 503，带 `X-CPRT-Result: rejected`、`X-CPRT-Code: ws_session_busy` 和 `Retry-After: 1`。HTTP/2 收包任务最多排队 50 ms，超限返回空 503 和 `remote_upload_busy`。两种拒绝均使用 `Cache-Control: no-store`。清除回源响应中的私有头。New API 的处理与版本兼容说明见[渠道配置](../docs/guides/channel-settings.md#传输资源与版本兼容)。

双向 TLS 端点 `/metrics` 提供进程累计值，SSH 采样新增原文总量 `raw_bytes` 和私有帧总量 `wire_bytes`。两项均汇总私有 HTTP 和 WebSocket create 流量。传输量包括帧头和未命中的 DELTA，原文仅在还原成功时计入一次。节省比例为 `(raw_bytes − wire_bytes) / raw_bytes`，负值表示流量增加。实际节省字节数 `saved_bytes` 最低为零。资源名为 `connections`、`h2`、`ws`、`uploads`、`decode`。分别查看 `limit_*`、`active_*`、`peak_*`，以及 `*_wait_us`、`*_held_us` 的累计等待和持有微秒数。立即获取的名额不计等待。拒绝及握手失败次数见 `ws_session_busy`、`remote_upload_busy`、`h2_busy`、`ws_handshake_failures`。最后一项统计已进入私有 HTTP/1.1 握手但未升级的非容量失败。

两个 HTTP 和两个 WS 任务各持有一帧及一份还原正文，按默认每份 24 MiB 约 192 MiB，改为 32 或 64 MiB 时分别约 256 或 512 MiB，另计帧头。启用缓存后，快照正文共用最多 128 MiB 的容量。被逐出的快照在最后一个解码引用释放前[仍占用这份容量](src/state.rs)。还需预留单个解码工作区、HTTP/2 连接窗口（默认三条各 8 MiB）、WS 读写缓冲、TLS 和分配器开销。载荷预算无法保证进程峰值。示例 systemd 单元以 `MemoryMax=512M` 限制整个服务。设置较高原文上限时，四个任务的收包与还原空间就可能用尽该额度。调高原文上限或连接数前须重新核定内存，按实测调整缓存或并发。
