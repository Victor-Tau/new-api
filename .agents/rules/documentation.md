# 文档与工程决策

- `AGENTS.md`、`web/AGENTS.md` 和 `.agents/rules/` 只写可执行的约束和命令入口。
- `README.md` 和 `docs/` 说明当前版本的部署、配置与使用。修改时核对源码、示例和站内链接。
- `.agents/notes/` 记录行为、架构、跨文件契约、存储与协议格式、配置、工具链或测试策略的非平凡取舍，包括重要的上游差异和事故教训。纯排版、常规 CRUD 和局部机械修改免写。

按[笔记规范](../skills/write-notes-like-deepseek/SKILL.md)检索活跃笔记。路径为 `{生命周期}/{分类}/yyyy-mm-dd-topic.md`，只用规定的六类，禁止建 `INDEX.md`。记录问题、决定、真实备选、收益与代价，并给出可复核的代码或测试。提案落地时同批转为 `implemented`。

事实变化就地同步。决定或理由翻转时新建笔记，部分取代则互链。完全取代时吸收旧文的独有约束，修正入站链接和源码锚点，用[归档工具](../skills/write-notes-like-deepseek/references/archiving.md)的 `archive-agent-note.ts <旧路径> --superseded-by <新路径>` 封存被替代的实现笔记，禁止手动移动或改写归档。放弃的提案仅在有防重犯价值时转为 `rejected`。

提交前在仓库根目录用 Node.js 和 npx 跑通 `make verify-notes`。改动锚点时运行 `make check-anchors` 并检查报告。用 `make notes-board` 生成本地看板，用 `make notes-board-bundle` 生成离线快照，两者均不提交。
