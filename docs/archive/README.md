# 历史文件说明

请勿在现役数据库执行下列历史 SQL。当前网关启动时自动迁移 PostgreSQL 表结构，跨数据库迁移见[部署指南](../deployment/deployment.md#从旧版迁移)。

| 文件 | 来源 | 归档原因 |
| --- | --- | --- |
| [`sql/migration_v0.2-v0.3.sql`](./sql/migration_v0.2-v0.3.sql) | `bin/` | One API 早期版本的手工迁移；重复执行会改坏用户额度 |
| [`sql/migration_v0.3-v0.4.sql`](./sql/migration_v0.3-v0.4.sql) | `bin/` | One API 早期版本的手工迁移；当前版本启动时自动迁移表结构 |
| [`images/ucloud.png`](./images/ucloud.png) | `docs/images/` | README 已不再展示该图片 |
