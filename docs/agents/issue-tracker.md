# Issue tracker: GitHub

本仓库的 issue 和 spec 统一存放在 GitHub Issues 中，所有操作均通过 `gh` CLI 完成。

## 操作规范

- **创建 issue**：`gh issue create --title "..." --body "..."`。多行正文请使用 heredoc。
- **读取 issue**：`gh issue view <number> --json number,title,body,labels,comments`。
- **列出 issue**：`gh issue list --state open --json number,title,body,labels,comments --jq '[.[] | {number, title, body, labels: [.labels[].name], comments: [.comments[].body]}]'`，按需搭配 `--label` 和 `--state` 过滤参数。
- **将 issue 设为父 issue 的子 issue（sub-issue）**：`gh issue create --parent <parent> ...`，或在创建后执行 `gh issue edit <parent> --add-sub-issue <child>`（需 `gh` 2.94+）。较旧版本的 `gh` 使用：`gh api --method POST repos/<owner>/<repo>/issues/<parent>/sub_issues -F sub_issue_id=<child-db-id>`（database id 获取方式见下方**阻塞依赖**）。若未启用 sub-issues，则在子 issue 正文顶部注明 `Part of #<parent>`。
- **阻塞依赖（Blocking）**：使用 GitHub 原生 **issue dependencies**（标准且在 UI 可见的表示方式）。添加依赖：`gh issue create --blocked-by <n>,<n> ...` 或 `gh issue edit <child> --add-blocked-by <blocker>`（需 `gh` 2.94+）。较旧版本的 `gh` 使用：`gh api --method POST repos/<owner>/<repo>/issues/<child>/dependencies/blocked_by -F issue_id=<blocker-db-id>`，其中 `<blocker-db-id>` 为阻塞 issue 的数字类型 **database id**（通过 `gh api repos/<owner>/<repo>/issues/<n> --jq .id` 获取，*不是* `#number` 或 `node_id`）。若原生依赖不可用，则退回在子 issue 正文顶部添加 `Blocked by: #<n>, #<n>`。当所有阻塞项均已关闭时，该 ticket 即解除阻塞。
- **统计未关闭的阻塞项**：`gh api repos/<owner>/<repo>/issues/<n> --jq .issue_dependencies_summary.blocked_by`（仅统计 open 状态的阻塞项，为 0 表示可以开始）。`gh issue view <n> --json blockedBy` 会包含已关闭的阻塞项，需配合过滤：`--jq '[.blockedBy.nodes[] | select(.state == "OPEN")] | length'`。
- **评论 issue**：`gh issue comment <number> --body "..."`。
- **添加 / 移除标签**：`gh issue edit <number> --add-label "..."` / `--remove-label "..."`。
- **关闭 issue**：先用 `gh issue comment <number> --body "..."` 发布说明，再执行 `gh issue close <number>`。（对已关闭的 issue 执行 `gh issue close --comment` 会丢弃评论且仍返回退出码 0。）

通过 `git remote -v` 自动推断目标仓库；在本地克隆目录中运行 `gh` 时会自动识别。

仅向用户自己的仓库提交 issue。除非用户本人拥有 `mattpocock/skills`（本套技能来源仓库），否则绝不向其提交 issue。在 fork 仓库中，`gh` 可能默认指向 upstream 父仓库，因此每次会话首次执行 `gh issue create` 之前，应先用 `gh repo view --json nameWithOwner` 检查目标仓库；若不是用户自己的仓库，须先向用户确认。

## 将 Pull Request 作为 Triage 入口

**PRs as a request surface: no.** *（若本仓库将外部 PR 视为需求请求，可改为 `yes`；`/triage` 会读取此标记。）*

当设为 `yes` 时，PR 与 issue 使用同一套标签和状态机，改用对应的 `gh pr` 命令：

- **读取 PR**：先执行 `gh pr view <number>`，再执行 `gh pr view <number> --comments`（非 TTY 环境下 `--comments` 只打印评论、不打印正文），并用 `gh pr diff <number>` 查看 diff。
- **列出待 triage 的外部 PR**：`gh api --paginate 'repos/{owner}/{repo}/pulls?state=open' --jq '.[] | select(.author_association | IN("OWNER","MEMBER","COLLABORATOR") | not) | {number, title, author: .user.login, author_association, labels: [.labels[].name]}'`。
- **评论 / 打标签 / 关闭**：`gh pr comment`、`gh pr edit --add-label`/`--remove-label`、`gh pr close`。

GitHub 的 issue 与 PR 共用同一套编号空间，因此单独的 `#42` 可能是其中任意一种：先用 `gh pr view 42` 解析，失败再回退到 `gh issue view 42`。

## 当技能要求 "publish to the issue tracker" 时

创建一个 GitHub issue。

## 当技能要求 "fetch the relevant ticket" 时

按上方**读取 issue** 的方式查看。

## Wayfinding 操作

供 `/wayfinder` 使用。**map** 是单个主 issue，**child** 子 issue 作为具体 ticket。

- **Map**：单个带有 `wayfinder:map` 标签的 issue，正文维护 `Notes` / `Decisions-so-far` / `Fog` 内容。创建命令：`gh issue create --label wayfinder:map`。
- **Child ticket**：作为 GitHub sub-issue 关联到 map（参见上方**将 issue 设为父 issue 的子 issue**）。若未启用 sub-issues，则将子 issue 添加到 map 正文的任务列表中，并在子 issue 正文顶部加上 `Part of #<map>`。标签为 `wayfinder:<type>`（`research` / `prototype` / `grilling` / `task`）。认领后将 ticket 指派给负责的开发者。
- **Blocking**：参见上方**阻塞依赖**。
- **Frontier 查询**：按 map 顺序列出未指派且没有未关闭阻塞项的 open sub-issues，排在最前面的优先：`gh api --paginate repos/{owner}/{repo}/issues/<map>/sub_issues --jq '.[] | select(.state == "open" and (.assignees | length) == 0 and .issue_dependencies_summary.blocked_by == 0) | "#\(.number) \(.title)"'`。若未启用 sub-issues，则从 map 的任务列表读取子项，并排除已有 assignee 或 `Blocked by` 行中仍存在未关闭 issue 的条目。
- **认领（Claim）**：`gh issue edit <n> --add-assignee @me`，作为会话的首次写操作。
- **解决（Resolve）**：先执行 `gh issue comment <n> --body "<answer>"`，再执行 `gh issue close <n>`，最后在 map 的 `Decisions-so-far` 中追加一条上下文指针（要点摘要 + 链接）。
