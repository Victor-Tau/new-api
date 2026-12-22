# 部署指南

服务端只发布 Linux amd64 版本。全部配置见[环境变量](./environment-variables.md)。

## 选择镜像或二进制

| 来源 | 内容 |
| --- | --- |
| `calciumion/new-api` 镜像 | 上游 [QuantumNous/new-api](https://github.com/QuantumNous/new-api) 发布的镜像，**不包含**本仓库的[定制特性](../architecture/fork-features.md) |
| 本仓库源码构建的镜像 | 包含定制特性，见下文 |
| 本仓库 [Releases](https://github.com/Victor-Tau/new-api/releases) 的二进制 | 包含定制特性，附 SHA-256 校验文件 |

已经运行定制版本的数据库不要直接换成上游镜像，上游代码不识别 VIP、返利等数据。

## Docker

在仓库根目录构建镜像：

```bash
docker build -t new-api:local .
```

使用 SQLite 启动单个实例，只监听本机：

```bash
mkdir -p data
docker run --name new-api -d --restart unless-stopped \
  -p 127.0.0.1:3000:3000 \
  -e TZ=Asia/Shanghai \
  -e SESSION_SECRET="$(openssl rand -hex 32)" \
  -v "$(pwd)/data:/data" \
  new-api:local
```

打开 <http://localhost:3000>，按向导创建管理员账号。SQLite 数据库保存在 `data/one-api.db`。重建容器时请沿用同一个 `SESSION_SECRET`，否则用户需要重新登录。

## Docker Compose

根目录的 [`docker-compose.yml`](../../docker-compose.yml) 默认启动 New API、PostgreSQL 和 Redis，并附有 MySQL 和 ClickHouse 日志库的注释示例。启动前请修改：

1. `image`：使用定制版本时改为 `new-api:local`。
2. PostgreSQL 和 Redis 的示例密码。服务定义和连接字符串中的密码必须一致。
3. `SESSION_SECRET`：取消注释并设为随机值，可用 `openssl rand -hex 32` 生成。
4. 使用 HTTPS 控制台时，设置 `SESSION_COOKIE_SECURE=true`，并在 `SESSION_COOKIE_TRUSTED_URL` 中填写公开的 HTTPS Origin。

```bash
docker compose up -d
docker compose logs -f new-api
```

## 二进制与 systemd

从 Releases 下载 `new-api-<tag>` 和 `checksums-linux.txt`，校验后运行：

```bash
sha256sum -c checksums-linux.txt
chmod +x new-api-v0.1.28
./new-api-v0.1.28 --port 3000 --log-dir ./logs
```

也可以在本地构建，产物写入 `build/`：

```bash
make build-web RELEASE_VERSION=v0.1.28
make build-linux-amd64 RELEASE_VERSION=v0.1.28
```

作为系统服务运行时，复制 [`deploy/new-api.service`](../../deploy/new-api.service)，修改用户名、目录和启动参数。环境变量写入工作目录下的 `.env`，样例见 [`deploy/.env.example`](../../deploy/.env.example)。

```bash
sudo cp deploy/new-api.service /etc/systemd/system/new-api.service
sudo systemctl daemon-reload
sudo systemctl enable --now new-api
```

## 反向代理

- 关闭响应缓冲，否则流式输出会延迟。
- 转发 WebSocket 升级请求，Realtime 和 Responses WebSocket 依赖它。
- 读取超时应大于 `STREAMING_TIMEOUT`（默认 300 秒）。
- 设置 `TRUSTED_PROXIES` 为代理自身的地址，规则见[可信代理与 IP 限流](../architecture/authentication.md#可信代理与-ip-限流)。

## 多节点

- 所有节点共用同一个主数据库，不能使用 SQLite。
- 所有节点使用相同的 `SESSION_SECRET`；共用 Redis 时 `CRYPTO_SECRET` 也必须相同。
- 建议只保留一个主节点，其余节点设置 `NODE_TYPE=slave`。
- 每个节点设置不同的 `NODE_NAME`。
- 需要跨节点共享限流额度时，使用同一个 Redis。各种拓扑的差异见[多节点 Redis 拓扑](../architecture/authentication.md#多节点-redis-拓扑)。

## 升级

1. 阅读 [CHANGELOG.md](../../CHANGELOG.md) 中从当前版本到目标版本的条目，特别是标有“升级前”和“升级注意”的内容。
2. 备份数据库和挂载的数据目录。
3. 替换镜像或二进制后，先启动主节点。主节点启动时会自动迁移表结构。
4. 确认主节点正常后，再升级从节点。
