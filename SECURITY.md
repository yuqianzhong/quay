# 安全策略（Security Policy）

## 支持的版本

当前仓库处于主动开发与演进阶段，安全修复将优先应用于最新发布的次版本与默认分支 `main`。

| 版本 | 是否提供安全支持 |
| --- | --- |
| `main` / 最新版本 | ✅ 支持 |
| 更早历史版本 | ❌ 不再维护 |

## 报告安全漏洞

如果你在 Quay 中发现了安全漏洞（例如`config.Secret` 脱敏绕过、**可信代理**校验缺陷、请求头/请求体限制失效或依赖组件漏洞），**请勿通过公开 GitHub Issue 披露细节**。

请通过以下方式私密报告：

1. **首选**：使用本仓库的 [GitHub Private Vulnerability Reporting](https://github.com/yuqianzhong/quay/security/advisories/new) 提交安全通告。
2. 报告中请尽量提供：
   - 受影响的包路径与版本（或 commit SHA）
   - 最小复现步骤或测试用例
   - 预期影响范围与可能的修复建议（可选）

## 响应与披露流程

- 我们会在收到私密报告后尽快确认受理并评估严重程度。
- 确认有效后，我们会优先准备修复补丁与回归测试，并与报告者同步发布时间。
- 补丁发布后，将通过 GitHub Security Advisory 公开致谢并披露修复版本。

## 自动化安全保障

仓库已集成以下持续安全机制：

- 每周定时及 PR 触发的 [`govulncheck`](.github/workflows/security.yml) Go 漏洞数据库扫描。
- [`Dependabot`](.github/dependabot.yml) 每周自动检测并升级 Go 模块及 GitHub Actions 依赖。
