# Domain Docs

说明各工程技能在探索代码库时应如何读取和遵循本仓库的领域文档。

本仓库当前采用 **`single-context`** 结构。

## 探索代码库前先阅读

- 仓库根目录的 **`GLOSSARY.md`**，或
- 若根目录存在 **`GLOSSARY-MAP.md`**：它会指向各上下文对应的 `GLOSSARY.md`，请阅读与当前主题相关的全部文件。
- **`docs/adr/`**：阅读与你即将改动区域相关的 ADR。在 `multi-context` 仓库中，也需检查 `src/<context>/docs/adr/` 下的上下文级架构决策。

若上述文件尚不存在，请**静默继续**——不要提示文件缺失，也不要主动建议提前创建。`/domain-modeling` 技能（通过 `/grill-with-docs` 和 `/improve-codebase-architecture` 触发）会在术语或决策真正落地时按需创建它们。

## 目录结构

`single-context` 仓库（绝大多数仓库，**本仓库当前采用此结构**）：

```
/
├── GLOSSARY.md
├── docs/adr/
│   ├── 0001-event-sourced-orders.md
│   └── 0002-postgres-for-write-model.md
└── src/
```

`multi-context` 仓库（根目录存在 `GLOSSARY-MAP.md`）：

```
/
├── GLOSSARY-MAP.md
├── docs/adr/                          ← 系统级决策
└── src/
    ├── ordering/
    │   ├── GLOSSARY.md
    │   └── docs/adr/                  ← 上下文级决策
    └── billing/
        ├── GLOSSARY.md
        └── docs/adr/
```

## 使用术语表中的词汇

当你的输出中涉及领域概念（如 issue 标题、重构提案、假设、测试名称）时，请严格使用 `GLOSSARY.md` 中定义的术语，不要漂移到术语表明确避免的同义词。

如果你需要的概念尚未出现在术语表中，这是一个重要信号：要么你在引入项目并不使用的自造词（需重新斟酌），要么确实存在领域模型缺口（记录下来交由 `/domain-modeling` 处理）。

## 显式标注 ADR 冲突

如果你的输出与现有 ADR 冲突，必须明确指出来，切勿静默覆盖：

> _与 ADR-0007（event-sourced orders）冲突，但值得重新讨论，因为……_
