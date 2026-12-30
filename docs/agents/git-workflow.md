# Git Workflow

本仓库采用 **GitHub Flow**（单一常驻主分支 `main` + 短生命周期功能分支 + Pull Request 合入），并通过 GitHub Repository Rulesets 强制执行保护规则（**管理员同样不豁免**）。

## 分支模型

- **常驻主分支 `main`**：唯一长期分支，始终保持可构建、测试通过、随时可打标签发版。禁止直接推送提交到 `main`，所有变更必须经由 Pull Request 合入。
- **短生命周期开发分支**：每次变更均从最新 `main` 切出独立分支（推荐单 Issue 单分支，避免长期集成分支），合入后自动删除远端源分支。
- **维护分支（按需）**：仅在未来稳定大版本需要并行维护历史版本时，从对应版本标签按需切出 `release/v<major>`（如 `release/v1`），日常开发不维护 `develop` 分支。

## 分支命名规范

统一使用 `<type>/<说明>` 格式，描述部分使用小写英文字母、数字与连字符（`kebab-case`，简短清晰，通常 2~5 个词）：

- **关联 Issue**：`<type>/<issue号>-<简短描述>`
  - 示例：`feat/9-http-middleware`、`fix/12-redact-nested-slice`、`refactor/15-config-loader`
- **不关联特定 Issue**：`<type>/<简短描述>`
  - 示例：`docs/branch-rules`、`chore/ci-setup`、`ci/go-test-workflow`

允许的 `<type>` 前缀（与 Conventional Commits 对齐）：

| 前缀 | 适用场景 |
| --- | --- |
| `feat` | 新功能或导出能力 |
| `fix` | 缺陷修复 |
| `refactor` | 不改变外部行为的重构 |
| `docs` | 文档与规范更新 |
| `test` | 补充或调整测试 |
| `perf` | 性能优化 |
| `ci` | CI/CD 工作流调整 |
| `chore` | 依赖、工具链、仓库杂项配置 |

## 提交与 Pull Request 规范

- **Conventional Commits**：提交信息与 PR 标题遵循 `<type>(<scope>): <描述>` 或 `<type>: <描述>`（如 `feat(httpx): 实现中间件链 (#9)`、`chore: 配置分支保护与 CI`）。
- **合并方式**：
  - 默认使用 **Squash and Merge**（以 PR 标题作为最终提交标题，保留提交明细），确保 `main` 历史线性、简洁、易于回滚与生成发布说明。
  - 若 PR 内部本身由多个独立、原子且均通过测试的提交组成，可按需使用 **Rebase and Merge**。
  - **禁止 Merge Commit**，保持严格的线性历史。
- **Issue 联动与清理**：在 PR 正文写明 `Closes #<n>`（或 `Fixes #<n>`）以在合入时自动关闭对应 Issue；仓库已开启合入后自动删除远端源分支，本地可及时清理对应分支或 worktree。
- **合入前提**：必须通过 GitHub Actions 必需状态检查 `ci`，并解决所有评审对话（conversation resolution）。

## 本地 Pre-commit 钩子

仓库内置原生 Git 钩子 `.githooks/pre-commit`，在新克隆仓库中执行以下命令一次即可启用。

```bash
git config core.hooksPath .githooks
```

当暂存区包含 Go 代码、模块文件或 lint 配置变更时，钩子按以下顺序执行检查。

1. 通过 `go -C tools tool -n golangci-lint` 获取工具路径，校验 `.golangci.yml`。首次运行时 Go 会下载依赖并编译工具，后续复用构建缓存。
2. 暂存与工作区 `.go` 文件的 `gofmt` + `gci` 格式与 import 分组检查（`golangci-lint fmt --stdin` 与 `golangci-lint fmt --diff ./...`）
3. 根模块、`examples/httpservice` 与 `migrate/mysqltest` 的 `golangci-lint run ./...` 静态检查
4. 根模块、`examples/httpservice` 与 `migrate/mysqltest` 的 `go vet ./...`
5. 根模块、`examples/httpservice` 与 `migrate/mysqltest` 的全量竞态单元测试 `go test -race -count=1 ./...`

[`tools/go.mod`](../../tools/go.mod) 通过 `tool` 指令管理 `golangci-lint` 和 `govulncheck`，由 Dependabot 每周检查更新。CI 按锁定版本下载 `golangci-lint` 官方二进制文件，Security 工作流通过 `go tool` 运行 `govulncheck`。在仓库根目录可直接运行以下命令检查根模块。

```bash
go tool -modfile=tools/go.mod golangci-lint run ./...
go tool -modfile=tools/go.mod govulncheck ./...
```

## 版本标签（Release Tags）

- 遵循 Go Modules 语义化版本规范：`v<major>.<minor>.<patch>`（如 `v0.1.0`、`v1.0.0`）。
- 已推送的 `v*` 标签受远端 Ruleset 保护，**禁止删除或覆盖**，以免破坏 Go Module Proxy（`proxy.golang.org` / `sum.golang.org`）校验和。

## 远端 GitHub 保护规则（Repository Rulesets）

仓库已启用以下两条 Ruleset，**均未配置任何 Bypass 角色（管理员同样不可豁免）**：

1. **`protect-main`**（目标：默认分支 `main`）
   - 禁止删除分支、禁止强制推送
   - 要求线性提交历史
   - 要求通过 Pull Request 合入（所需审批数 `0`，要求解决所有评审对话，仅允许 Squash / Rebase）
   - 要求 GitHub Actions 状态检查 `ci` 通过
2. **`protect-release-tags`**（目标：标签 `refs/tags/v*`）
   - 允许创建新的 `v*` 发布标签
   - 禁止删除、修改或强制推送已存在的 `v*` 标签
