# 采用 Koanf 原生环境变量 Provider 与双下划线分层及 snake_case 标签

我们决定移除自研的结构体 Schema 反射与手工环境变量解析引擎，改用 Koanf 官方 `providers/env/v2` 加载环境变量；统一使用 `snake_case` 作为 `koanf`（及配套 `json`）结构体标签风格，并约定环境变量以双下划线（`__`）表示嵌套层级、单下划线（`_`）保留为键名单词分隔符（如 `MYAPP_HTTP__READ_HEADER_TIMEOUT` 映射为 `http.read_header_timeout`）。配合 `mapstructure` 的 `ErrorUnused: true`，无需自研反射代码即可原生拦截 YAML、带前缀环境变量与覆盖层中的未知键。

## Considered Options

- **基于结构体 Schema 正向推导环境变量映射（原 ADR 0003）**：我们在首版尝试通过反射目标结构体的 `koanf` 标签正向推导单下划线环境变量并手工解析类型与校验未知变量；最终放弃该方案，因为它引入了约 720 行高耦合反射与解析代码，完全绕过了 Koanf 的环境变量生态，且维护成本远高于收益。
- **保留 `kebab-case` 标签并在 `WithEnv` 中将单下划线（`_`）强转为连字符（`-`）**：会破坏 Go 业务配置中普遍使用的 `snake_case` 字段标签（例如 `MYAPP_API_KEY` 会被错转为 `api-key` 而无法匹配 `koanf:"api_key"`）。

## Consequences

- `config` 包回退为面向 Koanf v2 的薄封装，环境变量解析与未知键校验全部复用 Koanf/`mapstructure` 社区标准能力；有特殊命名约定的调用方可通过 `WithProvider(env.Provider(...), nil)` 自定义 `TransformFunc`。
- `WithEnv` 要求传入非空前缀（避免加载系统全局环境变量触发 `ErrorUnused` 失败），所有嵌套配置键通过 `__` 在环境变量中无歧义表达。
- `httpx`、`log` 与示例配置的 `koanf`/`json` 标签统一为 `snake_case`。
