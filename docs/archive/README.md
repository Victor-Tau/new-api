# 历史文件说明

**请勿在现役数据库执行下列历史 SQL。** 1.0.0 仅支持全新安装。按[业务域分库](../deployment/deployment.md#业务域分库)准备独立的 PostgreSQL 空库，用 `domain-init` 初始化。运行服务只校验库归属和表结构，不会自动迁移旧库。旧版数据和备份须单独保留。

| 文件 | 来源 | 归档原因 |
| --- | --- | --- |
| [`sql/migration_v0.2-v0.3.sql`](./sql/migration_v0.2-v0.3.sql) | `bin/` | One API 早期版本的手工迁移；重复执行会改坏用户额度 |
| [`sql/migration_v0.3-v0.4.sql`](./sql/migration_v0.3-v0.4.sql) | `bin/` | One API 早期版本的手工迁移，与 1.0.0 的分库结构不兼容 |
| [`images/ucloud.png`](./images/ucloud.png) | `docs/images/` | README 已不再展示该图片 |
