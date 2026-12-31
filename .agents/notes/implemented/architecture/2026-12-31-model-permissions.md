# Agent Note: 两站按供应商和对外模型名核对授权

Status: implemented

## Problem

同一渠道可以转发多个供应商的模型，旧渠道分组还参与倍率和会员升降级。沿用渠道的模型全集生成目录会给同组用户增加权限。把不同组的黑名单合并又会误删其他组已授权的模型。访问目录、选择渠道和计费必须使用同一批已发布配置。

## Decision

[模型权限组](../../../../model/model_permission.go)使用模型资料中的供应商编号。精确名称和已有的名称匹配规则都针对对外模型名。草稿把范围写入按组编号隔离的配置，普通配置接口不能修改。保存时拒绝跨供应商名单项。发布前重新解析每组，先取供应商模型或白名单，再排除黑名单和停用项。模型转移供应商后，旧名单无法保留访问权。旧组首次指定供应商时，编辑器把原模型与所选供应商取交集，服务端要求明确填写白名单。停用已有的模型资料会让该模型同时从两站的旧组范围移除。

[两站配置](../../../../internal/publication/platform.go)携带同一份模型资料、供应商和范围。个人站在应用配置的事务内，逐渠道检查基准报价，按组、模型和渠道建立可用记录。零价有效。用户与密钥选择的交集限定候选组，用户可见的模型按名称去重。[模型目录](../../../../model/pricing.go)按模型和组缓存渠道实际支持的端点与插件报价。模型列表只合并获授权组的结果，API 列表与详情进一步限定到密钥选中的组。单独填写模型资料中的端点不会增加可用协议。共享执行前再次核对具体模型、渠道和实际选中的组。企业站在[合同和成员授权](./2026-12-29-contract-pricing.md)内取交集，模型列表按供应商筛选，合并同名模型并保留各合同和渠道的报价明细。

[个人站](../../../../service/retail_permission.go)首次启动冻结旧用户当时的可用组、自动顺序和默认组。旧渠道只保留与历史启用记录相交的模型。新组与旧组同名时停止沿用旧授权。新用户和明确清空授权的用户都从空集开始。访客只读取管理员标为公开的组。管理员更改授权需要验证操作身份。参考 [OWASP ASVS 5.0](https://asvs.owasp.org/) 与[授权指南](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)的默认拒绝和逐请求校验要求。

## Alternatives considered

- 根据厂商名称、模型前缀猜测或映射后的上游名称授权容易把别名纳入错误的组。已有资料未登记供应商时须先补录。
- 用每把密钥的倍率表示成员等级会在切换渠道时改变实扣。[个人站报价](../feature/2026-12-31-retail-pricing.md)按用户和对外模型计算，重试继续使用原报价。

## Consequences

升级后要先发布模型资料和权限组，再核对存量密钥。旧的默认组密钥在账号改为显式授权后需要重新选组。管理命令只在 `/api/group/?scope=permissions` 返回权限组选项。用户筛选和订阅升降级仍使用原分组列表。增删组、修改供应商或价格后，需等各站确认新配置。正在结算的请求保留原定价快照。模型列表缓存按身份隔离。新配置会增加站内投影和发布数据量。

## Verification

PostgreSQL 16.16 上运行 `go test -count=1 ./service ./model -run 'Test(RetailPermission|Freeze|PermissionGroups|OrganizationCandidates|ContractFloatingAndLocked)'`，覆盖名单、用户与密钥交集、重复迁移和合同。使用专用测试库执行 `TEST_DOMAIN_DATABASES=1 go test -count=1 ./router -run '^TestSharedRelaySiteCutover$'`，核对同一把多组密钥的目录、详情、调用、实扣和撤权后的上游次数。运行 `go test -count=1 ./controller -run '^TestRetailCatalogEndpointsFollowSelectedGroups$'`，核对同名模型的 Chat 与 Responses 分组、重复切换、去重和渠道停用。浏览器与客户端缓存无法主动收回已读到的目录，服务端对新请求重新授权。

`TestOwnedManagement` 检查管理命令的授权与订阅组选项、二次验证和未发布组拒绝。双站切换测试还用公开组、只有 Opus 的用户、获得两组的用户及单组密钥比对目录和详情，并验证删除 Opus 报价后立即收窄。前端 `platform.test.tsx` 检查旧组迁入时的交集和空名单校验。
