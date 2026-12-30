# 宝塔面板部署教程

本文使用宝塔终端运行本仓库的 1.0.0 安装器，再通过面板管理三个 HTTPS 站点。宝塔应用商店中的上游镜像使用[上游安装方法](https://docs.newapi.ai/zh/docs/installation/deployment-methods/bt-docker-installation)。已有单网关实例请先阅读[旧版处理说明](./deployment.md#从旧版迁移)。

## 前置要求

准备 Linux amd64 主机和[安装依赖](./deployment.md#四服务-docker-安装)。为平台、个人、企业各准备一个 HTTPS 域名。限制平台来源，避免他人抢先注册管理员。

## 步骤一：安装宝塔面板

尚未安装时，按[宝塔官网](https://www.bt.cn/new/download.html)说明安装面板并登录。

## 步骤二：安装 Docker

在面板的 Docker 页面按提示安装 Docker 服务。在终端执行 `docker compose version`，确认使用支持 `up --wait` 的 Compose v2。

## 步骤三：安装 New API

从[本仓库 Releases](https://github.com/Victor-Tau/new-api/releases)下载同一版本的 `install.sh` 与客户静态包，核对摘要。打开宝塔终端，在存放安装器的目录执行下列命令。替换域名和目标路径，目标目录须尚不存在，且位于所有网站根目录之外。

```sh
sh install.sh /srv/new-api-1 https://admin.example.com https://user.example.com https://biz.example.com
cd /srv/new-api-1
docker compose ps
```

安装器生成各服务独立的配置、凭据与证书，创建四个 PostgreSQL 实例并启动四个服务。不要把安装目录、`private/` 或 `state/` 设为站点目录。公网仅开放 HTTPS 入口。

## 配置说明

| 站点 | 网站配置 | 验收 |
| --- | --- | --- |
| 平台 | 将 `/platform/` 连同前缀转发到 `http://127.0.0.1:3000` | 检查 `/platform/api/status`，访问 `/platform/` 完成安装及二次验证 |
| 个人 | 静态根目录指向客户包的 `customer-dist/`，接口转发到 `http://127.0.0.1:3001` | 访问 `/retail/` 并核对 `/retail/api/site/bootstrap` |
| 企业 | 部署同版客户静态包，接口转发到 `http://127.0.0.1:3002` | 平台开户后用实际企业路径访问页面并检查站点配置 |

按[客户站 Nginx 示例](../../deploy/customer-site.conf.example)把两个客户站的 `location` 规则分别放入对应的 `server`，替换站点目录与上游端口。在同一台 Nginx 上只需在 `http` 层定义一次 `map`。检查面板自动生成的重写规则，确保站点前缀、查询串、Host 和 Origin 保持不变，接口错误不能回退到首页。验证配置后重载，按[反向代理要求](./deployment.md#反向代理)复核客户端地址、流式输出与 WebSocket。

按[渠道和回执说明](./environment-variables.md#渠道和回执)向模型服务提供凭据，再在平台发布配置并检查回执。

## 常见问题

### Q1：无法访问 3000 端口？

默认只监听宿主机回环地址。检查容器健康状态和面板的代理目标，从公网通过 HTTPS 域名和站点路径访问。

### Q2：登录后提示会话失效？

核对域名与对应 `private/<服务>.env` 中的 `SESSION_COOKIE_TRUSTED_URL`，保持站点间的密钥独立。修改环境变量后在安装目录重建对应服务，例如 `docker compose up -d --force-recreate retail`。

### Q3：数据如何持久化？

网站目录备份只覆盖静态文件。按[恢复步骤](./deployment.md#恢复)另行备份配置、状态目录和数据库卷。

### Q4：如何更新版本？

默认安装不支持面板单独拉取 `latest` 升级某一个容器。按目标版本的发布说明同时核对四个服务和客户页面，详见[升级限制](./deployment.md#在线升级)。
