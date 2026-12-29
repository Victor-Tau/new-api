# 宝塔面板部署教程

本文档说明如何使用宝塔面板的 Docker 功能部署 New API。

> [!NOTE]
> 宝塔应用商店和 `calciumion/new-api` 镜像提供的是上游版本，不包含本仓库的[定制特性](../architecture/fork-features.md)。本仓库仅发布 Linux amd64 服务端镜像，每套数据只运行一个网关容器。请先按[部署指南](./deployment.md#docker)选择本仓库的发布镜像，再使用方法二。

> 📖 官方文档：[宝塔面板部署](https://docs.newapi.ai/zh/docs/installation/deployment-methods/bt-docker-installation)

***

## 前置要求

| 项目    | 要求                                 |
| ----- | ---------------------------------- |
| 宝塔面板  | ≥ 9.2.0 版本                         |
| 推荐系统  | CentOS 7+、Ubuntu 18.04+、Debian 10+ |
| 服务器配置 | 至少 1 核 2G 内存                       |

***

## 步骤一：安装宝塔面板

1. 前往 [宝塔面板官网](https://www.bt.cn/new/download.html) 下载适合您系统的安装脚本
2. 运行安装脚本安装宝塔面板
3. 安装完成后，使用提供的地址、用户名和密码登录宝塔面板

***

## 步骤二：安装 Docker

1. 登录宝塔面板后，在左侧菜单栏找到并点击 **Docker**
2. 首次进入会提示安装 Docker 服务，点击 **立即安装**
3. 按照提示完成 Docker 服务的安装

***

## 步骤三：安装 New API

### 方法一：使用宝塔应用商店安装上游版本

1. 在宝塔面板 Docker 功能中，点击 **应用商店**
2. 搜索并找到 **New-API**
3. 点击 **安装**
4. 配置以下基本选项：
   - **容器名称**：可自定义，默认为 `new-api`
   - **端口映射**：默认为 `3000:3000`
   - **环境变量**：
     - `SESSION_SECRET`：会话密钥。应设为随机值；不设置时每次启动随机生成
     - `CRYPTO_SECRET`：加密密钥，默认与 `SESSION_SECRET` 相同
5. 点击 **确认** 开始安装
6. 等待安装完成后，访问 `http://您的服务器IP:3000` 即可使用

### 方法二：使用 Docker Compose

1. 在宝塔面板中创建网站目录，如 `/www/wwwroot/new-api`。如果尚未部署 PostgreSQL，可直接使用包含数据库的[完整 Compose 配置](./deployment.md#docker)。
2. 下例使用外部 PostgreSQL 和同机 HTTPS 反向代理。先创建网关容器可访问的数据库，在网站目录下的 `.env` 中填写随机生成的 `SESSION_SECRET` 和必填的 `SQL_DSN`。例如 `SQL_DSN=postgresql://user:password@db:5432/new-api`，请替换账号、密码、主机名和库名。再创建 `docker-compose.yml` 文件。

```yaml
services:
  new-api:
    image: ghcr.io/victor-tau/new-api:latest
    platform: linux/amd64
    stop_grace_period: 180s
    container_name: new-api
    restart: always
    env_file: .env
    ports:
      - "127.0.0.1:3000:3000"
    volumes:
      - ./data:/data
      - ./updates:/updates
    environment:
      - SESSION_SECRET=${SESSION_SECRET:?Set SESSION_SECRET in .env}
      - SQL_DSN=${SQL_DSN:?Set SQL_DSN in .env}
      - TZ=Asia/Shanghai
    healthcheck:
      test: ["CMD-SHELL", "wget -q -O - http://127.0.0.1:3000/platform/api/status | grep -q '\"success\":[[:space:]]*true' || exit 1"]
      interval: 30s
      timeout: 10s
      retries: 3
```

3. 在 `.env` 中启用 `SESSION_COOKIE_SECURE=true`，并将 `SESSION_COOKIE_TRUSTED_URL` 设为完整的 HTTPS 来源，例如 `https://example.com`。按[反向代理说明](./deployment.md#反向代理)把网站请求完整转发给 `127.0.0.1:3000`，保留站点前缀。限制安装期间的访问来源，然后在终端中进入目录并启动。

```bash
cd /www/wwwroot/new-api
docker compose up -d
```

4. 打开 `https://example.com/platform/` 完成安装。检查 `GET /platform/api/status` 返回 `{"success":true}`。个人控制台路径为 `/retail/`，客户端使用 `https://example.com/retail/v1`。企业用户使用平台分配的专属地址。

***

## 配置说明

### 主要环境变量

完整列表见[环境变量](./environment-variables.md)。

| 变量名                 | 说明                 | 是否必填   |
| ------------------- | ------------------ | ------ |
| `SESSION_SECRET`    | 会话密钥      | 生产环境必填 |
| `CRYPTO_SECRET`     | 加密密钥，默认与 `SESSION_SECRET` 相同 | 可选 |
| `SQL_DSN`           | PostgreSQL 主库地址，使用 `postgres://` 或 `postgresql://` | 必填 |
| `LOG_SQL_DSN`       | 独立 PostgreSQL 日志库地址，格式同主库。留空时共用主库 | 可选 |
| `REDIS_CONN_STRING` | Redis 连接字符串        | 可选     |

### 生成随机密钥

```bash
# 生成 SESSION_SECRET
openssl rand -hex 32

# 或使用 Linux 命令
head -c 32 /dev/urandom | xxd -p -c 64
```

***

## 常见问题

### Q1：无法访问 3000 端口？

方法二仅监听宿主机回环地址。请检查网关容器的健康状态和宝塔网站的代理目标。外部通过 HTTPS 域名和站点路径访问，无需向公网开放 3000 端口。

### Q2：登录后提示会话失效？

设置固定的 `SESSION_SECRET`。不设置时每次启动都会随机生成，重启后所有用户需要重新登录。示例值 `random_string` 会导致程序拒绝启动。

### Q3：数据如何持久化？

定期备份 PostgreSQL 主库、独立日志库、`.env` 和数据目录。完整 Compose 样例的主库使用 `pg_data` 卷，单独复制 `./data` 无法备份数据库。

### Q4：如何更新版本？

更新前备份数据库、配置、数据目录和 `updates/`。首次升级到多站点版本前，按[切换步骤](./deployment.md#从旧版迁移)提前变更客户端地址，排空旧回调并更新健康探针。企业开户后禁止直接切回不识别企业数据的旧镜像。方法二的示例跟随 `latest`，完成迁移准备后可在项目目录拉取并重建网关。

```bash
docker compose pull new-api &&
docker compose up -d new-api
```

Release 提供的 `compose.yaml` 固定镜像摘要，离线导入的镜像也可能固定为版本标签。请先按[部署指南](./deployment.md#从旧版迁移)核对迁移条件并更新镜像引用，或在符合条件时使用[在线升级](./deployment.md#在线升级)。

***

## 相关链接

- [官方文档](https://docs.newapi.ai/zh/docs/installation)
- [环境变量配置](https://docs.newapi.ai/zh/docs/installation/config-maintenance/environment-variables)
- [常见问题](https://docs.newapi.ai/zh/docs/support/faq)
- [GitHub 仓库](https://github.com/QuantumNous/new-api)

***

## 截图示例

![宝塔面板 Docker 安装](https://github.com/user-attachments/assets/7a6fc03e-c457-45e4-b8f9-184508fc26b0)
