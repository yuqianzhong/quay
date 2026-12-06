## Agent skills

### Issue tracker

本仓库的问题和规格说明统一使用 GitHub Issues 跟踪（通过 `gh` CLI 操作）。详见 `docs/agents/issue-tracker.md`。

- **逐项即时勾选**：每完成并验证一个任务项或 Acceptance Criterion，立即更新对应 Issue 正文将 `- [ ]` 改为 `- [x]`，禁止等所有任务结束或关闭后统一补勾。

### Triage labels

五个标准 triage 角色映射为简洁中文标签（`待评估`、`待补充`、`待AI处理`、`待人工处理`、`不予处理`）。详见 `docs/agents/triage-labels.md`。

### Domain docs

采用 `single-context` 结构（根目录 `GLOSSARY.md` 与 `docs/adr/`）。详见 `docs/agents/domain.md`。

### Git workflow

采用 **GitHub Flow**（单一 `main` + 短分支 + PR 合入，禁止直推 `main`，管理员同样不豁免）。详见 `docs/agents/git-workflow.md`。

- **分支命名**：关联 Issue 使用 `<type>/<issue号>-<简短描述>`（如 `feat/9-http-middleware`），其余使用 `<type>/<简短描述>`（如 `docs/branch-rules`）。
- **合并策略**：默认 Squash and Merge（允许 Rebase，禁用 Merge Commit），合入前须通过 `ci` 检查并解决评审对话。

## 代码规范

### 注释规范

- **语言与术语**：代码注释统一使用简体中文，并遵循 `GLOSSARY.md` 术语。
- **仅保留 Go 文档注释**：遵循 Go 官方文档注释最佳实践，仅编写包注释（`// Package <name> ...`，多文件包集中于 `doc.go`）和声明级文档注释（导出符号必须具备，紧贴声明并以标识符名称开头，使用标准 doc 语法如 `[Symbol]`、`// Deprecated:`）；注释只说明**它是什么、怎么用**（职责、用法、契约与并发安全性）。
- **不留行内与解释性注释**：禁止在函数体内部、代码块或行尾编写行内注释、步骤注释或解释“为什么这么做”的注释（代码通过清晰命名与结构自表达，设计权衡记入 `docs/adr/`）；编译指令与工具指令（如 `//go:embed`、`//go:generate`、`-- +goose Up`）原样保留。
