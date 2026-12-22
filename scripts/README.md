# 脚本

| 脚本 | 用途 | 用法 |
| --- | --- | --- |
| [`time_test.sh`](./time_test.sh) | 连续请求 `/v1/chat/completions`，输出每次的状态码和耗时，以及平均值和标准差 | `./scripts/time_test.sh <domain> <key> <count> [<model>]` |

`time_test.sh` 依赖 `curl`、`awk` 和 `bc`，固定使用 HTTPS，`<domain>` 不带协议前缀。模型默认为 `gpt-3.5-turbo`。每次请求都会真实调用上游并计费。

以下脚本与所在模块绑定，保留在原位：

| 脚本 | 用途 |
| --- | --- |
| [`electron/build.sh`](../electron/build.sh) | 构建前端、Go 二进制和桌面安装包，须在 `electron/` 下运行 |
| [`web/scripts/`](../web/scripts/) | 前端 i18n 同步、版权头和格式化工具，由 `web/package.json` 的 scripts 调用 |

构建、测试和本地开发命令见根目录 [`makefile`](../makefile)。
