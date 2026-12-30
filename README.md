<div align="center">

# Quay

**面向 Go HTTP 服务的模块化基础库**

[![CI](https://github.com/yuqianzhong/quay/actions/workflows/ci.yml/badge.svg)](https://github.com/yuqianzhong/quay/actions/workflows/ci.yml)
[![Security](https://github.com/yuqianzhong/quay/actions/workflows/security.yml/badge.svg)](https://github.com/yuqianzhong/quay/actions/workflows/security.yml)
[![codecov](https://codecov.io/gh/yuqianzhong/quay/graph/badge.svg)](https://codecov.io/gh/yuqianzhong/quay)
[![Go Reference](https://pkg.go.dev/badge/github.com/yuqianzhong/quay.svg)](https://pkg.go.dev/github.com/yuqianzhong/quay)
[![Go Version](https://img.shields.io/github/go-mod/go-version/yuqianzhong/quay)](go.mod)
[![Release](https://img.shields.io/github/v/release/yuqianzhong/quay?include_prereleases)](https://github.com/yuqianzhong/quay/releases)
[![License](https://img.shields.io/github/license/yuqianzhong/quay)](LICENSE)

</div>

---

Quay 提供 **结构化日志（`log`）**、**业务错误（`errs`）**、**HTTP 服务端基础设施（`httpx`）**、**分层配置加载（`config`）** 与 **SQL 数据库迁移（`migrate`）** 五个可按需组合的顶层包，帮助 Go HTTP 服务以克制、清晰、贴近标准库的方式快速建立生产级底座。

## 为什么叫 Quay？

**Quay**（/kiː/）意为「码头」「渡口泊位」——它是连接陆地与航道的坚实泊岸。往来船只在这里停靠、装卸、补给与启航，货物由此井然有序地流转。

在后端服务体系里，每一个业务应用都是一艘驶向各自航线的船，而请求流量、运行配置、链路日志、错误契约与数据结构变迁则是日夜不息的货物与航道。**Quay 不想成为替你掌舵的黑盒大框架，而愿做一座稳固、开放、边界清晰的「服务渡口」**：

- **有序靠岸（`httpx`）**：外部 HTTP 请求在渡口泊位统一接入——校验或生成 `request_id`、按**可信代理**解析客户端真实地址、记录结构化访问日志、兜底 panic，并在停泊关闭时完成优雅关停。
- **统一货单（`errs`）**：业务领域只需声明协议无关的**错误模板**与**业务错误**，在渡口边界由传输层映射为标准 HTTP 状态码与安全错误响应，不把内部实现细节泄露到岸外。
- **贯通航迹（`log`）**：基于标准库 `log/slog`，通过请求上下文将 `request_id`、`client_ip` 等**规范上下文字段**自动透传到每一条业务日志顶层。
- **分级装卸（`config`）**：从结构体默认值开始，按调用方指定的顺序合并各**配置层**。用 `config.Secret` 保存需要在日志和 JSON 中脱敏的配置值。
- **独立航道（`migrate`）**：SQL schema 变更作为显式交付任务独立执行，与 HTTP 服务启动解耦，主库本身不携带任何具体数据库驱动依赖。

你可以只停靠其中一座泊位（单独引入某个包），也可以把整套设施自然拼接，让业务代码始终专注在自己的航程上。

## 核心特性

- **按需组合，零框架锁定**：按职责拆分为五个顶层包；`log` 与 `errs` 零第三方依赖，可独立用于任意 Go 项目。
- **拥抱标准库与原生生态**：基于 `log/slog`、`net/http`、原生 `chi.Router`、Koanf v2 与 Goose v3；不封装私有路由 DSL，不对成功响应强套统一信封（详见 [ADR 0002](docs/adr/0002-error-only-envelope-and-native-chi.md)）。
- **协议无关的错误语义**：`errs` 用稳定的字符串**业务错误码**标识错误。由 `httpx` 将 10 个内置**错误类别**（Error Kind）映射为默认 HTTP 状态码，并支持按需覆写（详见 [ADR 0001](docs/adr/0001-protocol-agnostic-error-kind.md)）。
- **Koanf 原生配置层**支持 YAML、环境变量、显式覆盖和自定义 Provider。环境变量以 `__` 分层并保留键名中的 `_`，启动时拒绝合并结果中的未知键。见 [ADR 0004](docs/adr/0004-native-koanf-env-and-snake-case.md)。
- **生产安全默认值**：`httpx.Server` 内置读写与优雅关停超时、1MiB 请求头/请求体上限、默认屏蔽 `/healthz` 访问日志噪音，且不隐式接管进程信号。

## 模块一览

| 包路径 | 职责 | 核心能力 | 外部依赖 |
| --- | --- | --- | --- |
| [`log`](log/doc.go) | 结构化日志 | `json` / `text` / `console` 三种**输出格式**、动态 `LevelVar`、**上下文属性**与**规范上下文字段**自动注入 | 零外部依赖 |
| [`errs`](errs/doc.go) | 业务错误 | 不可变**错误模板**、10 种协议无关**错误类别**、`errors.Is`/`As` 互操作、显式堆栈采集、`slog.LogValuer` | 零外部依赖 |
| [`httpx`](httpx/doc.go) | HTTP 服务端 | 原生 `chi.Router` 适配、标准中间件链、`ErrorHandler`、`DecodeJSON`/`WriteJSON`、`/healthz` 与优雅关停 | `chi/v5` |
| [`config`](config/doc.go) | 分层配置 | 按序合并**配置层**、拦截未知键、顶层 `Validate()` 校验、`Secret` 自动脱敏 | `koanf/v2`、`providers/env/v2`、`mapstructure/v2` |
| [`migrate`](migrate/doc.go) | SQL 数据库迁移 | 无全局状态 Goose v3 封装、仅支持 SQL 文件（`embed.FS`/`fs.Sub`）、显式 `Up`/`Status`/`Down`/`DownTo` | `goose/v3`（不含 SQL 驱动） |

### 模块依赖关系

```mermaid
flowchart LR
    app["业务应用 / chi.Router"]
    httpx["httpx"]
    config["config"]
    migrate["migrate"]
    errs["errs (零依赖)"]
    log["log (零依赖)"]

    app --> httpx
    app --> config
    app --> migrate
    app --> errs
    app --> log
    httpx --> errs
    httpx --> log
```

## 安装

要求 **Go 1.27** 及以上版本（与 [`go.mod`](go.mod) 保持一致）：

```bash
go get github.com/yuqianzhong/quay
```

按需导入对应子包：

```go
import (
    "github.com/yuqianzhong/quay/config"
    "github.com/yuqianzhong/quay/errs"
    "github.com/yuqianzhong/quay/httpx"
    "github.com/yuqianzhong/quay/log"
    "github.com/yuqianzhong/quay/migrate"
)
```

## 快速开始

### 1. 组合 `log` + `errs` + `httpx` 启动 HTTP 服务

```go
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os/signal"
	"syscall"

	"github.com/go-chi/chi/v5"

	"github.com/yuqianzhong/quay/errs"
	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/log"
)

var ErrGreetingNotFound = errs.New("greeting.not_found", errs.NotFound, "greeting not found")

func main() {
	logOpts := log.NewOptions()
	logOpts.Service = "hello-quay"
	logOpts.Format = "console"

	cleanup, err := log.Init(logOpts)
	if err != nil {
		panic(err)
	}
	defer func() { _ = cleanup() }()

	logger := slog.Default()
	eh := httpx.NewErrorHandler(httpx.WithLogger(logger))

	r := chi.NewRouter()
	r.Get("/api/v1/greetings/{name}", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
		name := chi.URLParam(r, "name")
		if name == "unknown" {
			return ErrGreetingNotFound.WithMessage("unknown recipient")
		}
		logger.InfoContext(r.Context(), "greeting sent", slog.String("name", name))
		return httpx.WriteJSON(w, http.StatusOK, map[string]string{
			"message": "Welcome to Quay, " + name,
		})
	}))

	srv, err := httpx.NewServer(
		httpx.NewServerOptions(),
		r,
		httpx.WithServerLogger(logger),
		httpx.WithServerErrorHandler(eh),
	)
	if err != nil {
		panic(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.Run(ctx); err != nil {
		logger.Error("http server exited", slog.Any("error", err))
	}
}
```

默认情况下，`httpx.Server` 会按固定顺序挂载 `RequestID → TrustedProxyIP → AccessLog → Recoverer` 中间件链，自动提供 `/healthz` 存活探针。上例请求 `/api/v1/greetings/unknown` 会得到 HTTP 404、`X-Request-ID` 响应头和以下 JSON 正文。

```json
{"code":"greeting.not_found","message":"unknown recipient"}
```

#### 业务错误码与客户端插值

从 v1.1 升级到 v1.2 时，Go 模块路径保持不变。`errs.New` 的首个参数、`Template.Code()`、`Error.Code()` 和 `httpx.ErrorResponse.Code` 均由 `int` 改为 `string`。调用方需要同步迁移错误模板和客户端的 JSON 解码逻辑。

业务错误码须匹配 `^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`，否则 `errs.New` 会立即 panic。已发布的码是对外契约，新增错误时请使用新码。`errors.Is` 按完整的业务错误码匹配，`errs.From` 按深度优先顺序提取首个业务错误。

```go
var ErrTooLarge = errs.New("upload.too_large", errs.InvalidArgument, "file too large")

func checkSize(sizeMB, maxMB int) error {
	if sizeMB > maxMB {
		return ErrTooLarge.WithParams(map[string]any{"max_mb": maxMB})
	}
	return nil
}
```

当处理器返回 `checkSize(120, 100)` 时，`httpx` 根据 `errs.InvalidArgument` 返回 HTTP 400。

```json
{"code":"upload.too_large","message":"file too large","params":{"max_mb":100}}
```

客户端可按 `code` 查找本地化文案，用 `params` 插值，缺少译文时显示 `message`。参数会同时写入响应和结构化日志，只传入可公开且能编码为 JSON 的数据。参数为空或无法编码时，响应省略 `params`。

`WithParams` 每次返回新的业务错误，按顶层键合并，同名键以后一次为准。含有循环引用的参数无法用 JSON 表达，本次合并会被忽略。`Params()` 返回防御性副本。对于含私有字段且不能通过 JSON 无损还原的值，副本以 `jsontext.Value` 保留该参数的 JSON 表示。

| 内置错误模板 | 业务错误码 | 默认 HTTP 状态码 |
| --- | --- | --- |
| `httpx.ErrInvalidBody` | `common.invalid_request_body` | 400 |
| `httpx.ErrInternal` | `common.internal_error` | 500 |
| `httpx.ErrDeadlineExceeded` | `common.deadline_exceeded` | 504 |

### 2. 分层配置加载与自动脱敏（`config`）

`config.Load` 从结构体的预填默认值开始，按选项传入顺序合并配置层。下面的应用先读取可选 YAML 文件，再读取 `MYAPP_` 环境变量，最后覆写日志级别。例如，`MYAPP_HTTP__READ_HEADER_TIMEOUT=3s` 设置 `http.read_header_timeout`，`MYAPP_DSN` 设置顶层 `dsn`。

```go
type AppConfig struct {
	HTTP httpx.ServerOptions `json:"http" koanf:"http"`
	Log  log.Options         `json:"log"  koanf:"log"`
	DSN  config.Secret       `json:"dsn"  koanf:"dsn"`
}

func (c *AppConfig) Validate() error {
	var dsnErr error
	if c.DSN == "" {
		dsnErr = errors.New("dsn is required")
	}
	return errors.Join(c.HTTP.Validate(), c.Log.Validate(), dsnErr)
}

func loadConfig(path string) (*AppConfig, error) {
	cfg := &AppConfig{
		HTTP: *httpx.NewServerOptions(),
		Log:  *log.NewOptions(),
	}
	if err := config.Load(cfg,
		config.WithFile(path),
		config.WithEnv("MYAPP"),
		config.WithOverrides(map[string]any{"log.level": "debug"}),
	); err != nil {
		return nil, err
	}
	slog.Info("config loaded", slog.Any("config", cfg))
	return cfg, nil
}
```

`WithFile("")` 会跳过可选文件，也可以多次传入 `WithFile` 叠加文件。其他格式或配置服务可通过 `WithProvider(provider, parser)` 加入任意位置。

`Load` 合并所有配置层后，在解码时检查结果中的未知键。如果后续配置层整体替换了先前的子树，该位置只解码替换后的值。解码成功后，`Load` 调用顶层配置的 `Validate()`。日志与 JSON 将非空 DSN 显示为 `[REDACTED]`，建立数据库连接时用 `cfg.DSN.Value()` 读取原文。

整份配置需要格式化或记录到日志时，请导出 `Secret` 值字段及其各级父字段。映射的键使用普通的非敏感字符串，敏感内容放在映射值中。如果类型含有私有敏感状态，应在该类型上显式实现所用的输出接口，例如 `slog.LogValuer`、`fmt.Stringer` 和 `fmt.GoStringer`，只输出可公开的信息。

### 3. 显式数据库迁移（`migrate`）

数据库迁移建议通过独立部署任务或 CLI 子命令执行，由调用方自行引入数据库驱动与管理 `*sql.DB`：

```go
migrator, err := migrate.New(db, migrate.DialectMySQL, migrationsFS)
if err != nil {
	return err
}

results, err := migrator.Up(ctx)
```

更多关于 `Status`、`Down`、`DownTo` 与本地 MySQL 8 集成测试说明请查阅 [`migrate/README.md`](migrate/README.md)。

## 完整示例服务

仓库在独立子模块 [`examples/httpservice`](examples/httpservice/README.md) 中提供了一个端到端可运行的笔记 REST 服务，完整演示：

- `默认值 → YAML → 环境变量 → 命令行显式覆盖` 四层配置加载、顶层校验与 DSN 自动脱敏
- 独立迁移命令（`cmd/migrate`）配合 MySQL 8 执行 `status` / `up` / `down` / `down-to`
- HTTP 服务（`cmd/server`）挂载原生 `chi.Router`、链路 `request_id` 透传与信号优雅关停

按照 [`examples/httpservice/README.md`](examples/httpservice/README.md) 即可从空 MySQL 8 容器完整跑通。

## 文档导航

- [领域术语表 (`GLOSSARY.md`)](GLOSSARY.md) — 项目统一术语与命名约定
- [架构决策记录 (`docs/adr/`)](docs/adr/)
  - [ADR 0001：协议无关的 Error Kind 与 HTTP 状态映射](docs/adr/0001-protocol-agnostic-error-kind.md)
  - [ADR 0002：仅错误响应统一信封与保留原生 chi 路由](docs/adr/0002-error-only-envelope-and-native-chi.md)
  - [ADR 0004：Koanf 原生环境变量 Provider、双下划线分层与 snake_case 标签](docs/adr/0004-native-koanf-env-and-snake-case.md)
- [Git 工作流与 CI 规范 (`docs/agents/git-workflow.md`)](docs/agents/git-workflow.md)
- [安全策略 (`SECURITY.md`)](SECURITY.md)

## 开发与质量保障

### 本地开发检查

克隆仓库后，建议启用内置的 Git `pre-commit` 钩子。

```bash
git config core.hooksPath .githooks
```

[`tools/go.mod`](tools/go.mod) 统一锁定 `golangci-lint` 和 `govulncheck` 的版本，无需全局安装。三个代码模块共用[同一份 lint 规则](.golangci.yml)，要求使用 `encoding/json/v2` 或 `encoding/json/jsontext` 处理 JSON、使用 `math/rand/v2` 生成伪随机数。

```bash
# 格式化检查与静态检查
golangci_bin="$(go -C tools tool -n golangci-lint)"
"$golangci_bin" config verify
"$golangci_bin" fmt --diff ./...
"$golangci_bin" run ./...
(cd examples/httpservice && "$golangci_bin" run ./...)
(cd migrate/mysqltest && "$golangci_bin" run ./...)

# 全量竞态测试与覆盖率统计
go test -race -count=1 -cover ./...
go -C examples/httpservice test -race -count=1 ./...
go -C migrate/mysqltest test -race -count=1 ./...
```

### 自动化工作流

本仓库通过 GitHub 自动化能力保障代码质量与依赖健康：

- **持续集成（[`.github/workflows/ci.yml`](.github/workflows/ci.yml)）**：在每次 PR 与合入 `main` 时运行 `golangci-lint` v2、`go vet`、全模块竞态测试，并生成覆盖率摘要上报至 Codecov。
- **[漏洞扫描](.github/workflows/security.yml)** 在依赖或代码变更后及每周定时运行 `govulncheck`，覆盖根模块、`examples/httpservice` 和 `migrate/mysqltest`。
- **[依赖自动升级](.github/dependabot.yml)** 由 Dependabot 每周检查三个代码模块、独立工具模块 `tools` 和 GitHub Actions 的依赖更新，按组提交次版本与补丁更新 PR。
- **发布说明自动分类（[`.github/release.yml`](.github/release.yml)）**：按标签自动归类 Release Notes。

## License

本项目基于 [MIT License](LICENSE) 开源。
