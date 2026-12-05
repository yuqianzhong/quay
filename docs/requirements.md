# Sunhe 首版需求

评审稿，2026 年 12 月 5 日

## 目标

**Sunhe 是一个全新的 Go HTTP 服务基础库。** 首版采用 **chi v5、Goose v3 和 Koanf v2**，提供日志、业务错误、HTTP 服务、配置加载和数据库迁移。Sunhe 参考 `huiliaoai/log` 和 `huiliaoai/lrpc` 的已有能力，按新服务的使用方式定义自己的接口和默认行为。

项目仓库为 [yuqianzhong/sunhe](https://github.com/yuqianzhong/sunhe)。建议使用单个 Go module，路径为 `github.com/yuqianzhong/sunhe`。最低 Go 版本建议为 1.27。各包按需导入，由应用在 `main` 里组装。

## 首版功能

### 日志（`log`）

- 基于标准库 `log/slog`，提供 JSON／文本／终端输出、动态调级、多目标输出和幂等资源清理。
- 上下文字段在日志顶层输出，同名键以后写入的值为准。HTTP 访问日志和业务日志共用 `request_id`。业务代码可以直接用 `slog.InfoContext`，应用按需创建独立 logger 或显式初始化进程默认 logger。

### 业务错误（`errs`）

- 定义统一的业务错误类型，包含稳定的业务数字码、可公开消息和原始错误。共享错误模板可以安全复用，每次请求派生自己的错误实例。
- 支持标准库的 `errors.Is`、`errors.As`、`fmt.Errorf` 的 `%w` 包装和 `errors.Join` 聚合。堆栈由需要诊断的入口显式采集，HTTP 状态映射由 `httpx` 负责。 [Go `errors` 文档](https://pkg.go.dev/errors)

### HTTPX（`httpx`）

- 首版服务端协议为 HTTP，使用 chi v5 路由和标准库 `net/http`。业务路由可接入普通 `http.Handler` 和标准 HTTP 中间件。 [chi 文档](https://github.com/go-chi/chi)
- 提供请求 ID、访问日志、panic 恢复、`/healthz` 和带超时的优雅关停。请求 ID 写入响应头和请求上下文。启用客户端 IP 转发解析时，只接受来自已配置可信代理的转发头。
- 按错误语义返回 `4xx` 或 `5xx`。错误 JSON 使用 `code`、`message`，客户端通过 `X-Request-ID` 获取排查标识。未知错误和未写出响应的 panic 统一返回通用 `500`，原始错误和诊断信息留在服务日志。

### 配置（`config`）

- 使用 Koanf v2，每次加载使用独立实例。应用在启动时把配置加载到自己的 Go 结构体。同一字段的优先级从低到高为 **默认值 → YAML → 环境变量 → 显式覆盖**。
- 支持省略 YAML 并仅用环境变量启动。显式指定的文件必须存在。环境变量支持应用指定前缀，配置键中的点和连字符转为下划线，例如 `order-api` 服务的 `http.bind-port` 对应 `ORDER_API_HTTP_BIND_PORT`。
- 启动时校验未知 YAML 键、配置类型和必填项。错误指出具体字段或配置来源，敏感值不进入错误消息和日志。覆盖规则能区分未设置和显式设置的 `false`、`0`。 [Koanf 文档](https://github.com/knadh/koanf)

### 数据库迁移（`migrate`）

- 使用 Goose v3，接收应用提供的 `*sql.DB`、数据库方言和 SQL 文件系统，支持 `embed.FS`。数据库驱动和连接池由应用管理。
- 提供显式的 `up`、`status` 和 `down` 操作。生产由独立部署任务执行迁移，HTTP 服务启动路径不执行迁移。`up` 失败时向部署任务返回错误和可定位的迁移版本。`down` 由调用方显式触发。
- 建议用 MySQL 作为首个集成验证方言，评审时根据首版目标服务的数据库确认。 [Goose Provider 文档](https://pkg.go.dev/github.com/pressly/goose/v3#NewProvider)

## 参考能力与首版选型

| 参考能力 | 参考实现 | Sunhe 选型 |
| --- | --- | --- |
| 结构化日志、动态调级、请求上下文 | 重写后的 `huiliaoai/log` | `log` 基于 `log/slog` 提供日志配置和 Handler。 |
| 业务码与错误包装 | `huiliaoai/lrpc` 的 [`errors/code`](https://github.com/huiliaoai/lrpc/tree/0da193e556ce0efa7bb72f89da097a29300c2ea3/errors/code) | `errs` 定义自己的业务错误模型，错误包装、匹配和聚合使用 Go 标准库。 |
| HTTP 路由、中间件、健康检查和关停 | `lrpc` 的 Gin 服务端 | HTTPX 使用 chi v5 和 `net/http`。应用按需接入 CORS 等中间件。 |
| 分层配置与启动校验 | `lrpc` 的 Viper、Cobra 和 `pflag` 绑定 | `config` 使用 Koanf v2 加载配置，命令行参数由应用入口解析。 |
| 数据库连接 | `lrpc` 的 MySQL 连接配置 | 应用通过 `database/sql` 管理连接。`migrate` 用 Goose v3 执行 SQL 迁移。 |

缓存、ORM、告警等能力由各应用按需接入。

## 发布验收

- [ ] 从零搭建一个可运行的 HTTP 示例。示例演示加载配置、初始化日志、注册 chi 路由和通过独立命令执行 Goose 迁移，运行说明足够让使用者从空库跑通。
- [ ] 用示例服务验证配置四层覆盖、无文件启动、非法配置报错和敏感值脱敏。检查只使用日志或业务错误的调用方可以独立编译和运行。
- [ ] 验证包装和聚合后仍能识别业务错误，HTTP 状态码符合错误语义。测试请求 ID 在响应和日志中一致，未知错误及 panic 响应使用安全的公开消息，关停期间在途请求可在限时内完成。
- [ ] 在选定数据库方言上验证空库首次迁移、重复 `up`、版本查询、失败后可定位，以及对带回滚 SQL 的迁移执行显式 `down`。

## 待评审决定

| 决策 | 当前建议与确认依据 |
| --- | --- |
| HTTP 流式响应 | 根据 Sunhe 首版目标场景确定是否需要 SSE。当前示例以普通 HTTP 请求和 JSON 响应为主。 |
| 首个数据库方言 | 建议先用 MySQL 验证 Goose，按首版使用场景确认。 |
| Go 版本 | 建议最低版本为 Go 1.27，在首版构建环境中验证。 |

## 参考项目

| 项目 | 评审时的提交 | 相关位置 |
| --- | --- | --- |
| [`huiliaoai/log`](https://github.com/huiliaoai/log) | [`e80c61c`](https://github.com/huiliaoai/log/commit/e80c61c91f3560d4260a905952f4e0690879e399)，`feat/slog-rewrite` | `README.md`、`docs/adr/`、`log.go`、`context.go` |
| [`huiliaoai/lrpc`](https://github.com/huiliaoai/lrpc) | [`0da193e`](https://github.com/huiliaoai/lrpc/commit/0da193e556ce0efa7bb72f89da097a29300c2ea3) | `config.go`、`app.go`、`server/http/`、`errors/code/`、`options/mysql.go` |

访问 `log` 和 `lrpc` 需要相应的 GitHub 仓库权限。
