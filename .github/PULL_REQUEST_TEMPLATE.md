## 变更说明

列出在 `issue.md` 预先登记的全部 ISS 编号和验收结果。已解决事项连同验证记录移至 `docs/issues.md`。

说明改动原因、影响范围和需要重点复核的地方。

## 验证记录

注明[测试环境](../docs/deployment/local-development.md#选择测试环境)、提交 SHA、结果和未覆盖项。选本机时列出命令和关键依赖版本，选远程时附 GitHub Actions 链接。两处都运行时分开列出。

## 提交前检查

- [ ] 已运行 `make verify-issues` 检查对应编号，每个实施提交均引用此前登记的事项。合并时保留登记与实施的先后顺序。
- [ ] 已检查差异，未包含无关文件或敏感凭据。
- [ ] 已核对现役文档，为非平凡改动新增或更新决策笔记，并通过涉及包的单测、`make verify-notes` 和 `make check-anchors`。
