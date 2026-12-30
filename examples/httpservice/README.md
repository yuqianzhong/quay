# Quay HTTP 示例服务（独立子模块）

本目录是 Quay 首版基础库（`log`、`errs`、`httpx`、`config`、`migrate`）的完整可运行示例服务。

为确保仓库根模块 `github.com/yuqianzhong/quay` **不携带任何具体数据库驱动依赖**，本示例采用独立的子 Go module（`examples/httpservice/go.mod`）引入 `github.com/go-sql-driver/mysql`，并通过本地 `replace` 引用仓库根模块。

## 目录结构

```text
examples/httpservice/
├── go.mod / go.sum                 # 独立子模块，承载 MySQL 驱动
├── config.example.yaml             # 四层配置层示例文件
├── config.go                       # 默认值 → YAML → 环境变量 → 显式覆盖加载与校验
├── errors.go                       # 包级不可变错误模板定义（errs.New）
├── store.go                        # MySQLNoteStore 与 MemoryNoteStore
├── app.go                          # 原生 chi.Router 路由注册与处理器实现
├── migrate_cmd.go                  # 独立数据库迁移命令核心实现（up / status / down / down-to）
├── migrations/                     # 内嵌 Goose SQL 迁移脚本（含 Up / Down）
├── cmd/
│   ├── migrate/main.go             # 独立迁移命令行入口（与 HTTP 启动解耦）
│   └── server/main.go              # HTTP 服务可执行入口（带信号优雅关停）
└── *_test.go                       # 模块隔离、配置、HTTP 与真实 MySQL 8 端到端测试
```

## 从空 MySQL 8 数据库完整跑通

以下命令均在 `examples/httpservice/` 目录下执行：

```bash
cd examples/httpservice
```

### 1. 启动空 MySQL 8 容器

使用仓库自带的 MySQL 8 Compose 配置启动一个空库（默认端口 `3306`，库名 `quay`，密码 `quay`）：

```bash
docker compose -f ../../migrate/docker-compose.mysql.yml up -d --wait
```

如需指定其他宿主机端口，可设置 `QUAY_MYSQL_PORT`（例如 `QUAY_MYSQL_PORT=13306`），并同步调整后续命令中的 DSN 端口。

### 2. 使用独立迁移命令初始化数据库

数据库迁移刻意与 HTTP 服务启动解耦，需通过独立命令 `cmd/migrate` 显式执行：

```bash
# 查看迁移状态（空库阶段两条迁移均为 pending）
go run ./cmd/migrate -config ./config.example.yaml status

# 首次执行全部待应用迁移
go run ./cmd/migrate -config ./config.example.yaml up

# 重复执行 up 具备幂等性（输出 no pending migrations）
go run ./cmd/migrate -config ./config.example.yaml up

# 再次查看迁移状态（全部为 applied 并记录应用时间）
go run ./cmd/migrate -config ./config.example.yaml status
```

如需对带回滚 SQL 的迁移执行显式回滚：

```bash
# 单步回滚最近一条迁移（00002_add_notes_tag.sql）
go run ./cmd/migrate -config ./config.example.yaml down

# 回滚到指定版本（例如回滚至 0 清空已应用版本）
go run ./cmd/migrate -config ./config.example.yaml down-to 0

# 重新迁移以便启动 HTTP 服务
go run ./cmd/migrate -config ./config.example.yaml up
```

### 3. 启动 HTTP 示例服务

#### 方式 A：YAML + 环境变量 + 命令行显式覆盖（四层配置层）

```bash
QUAY_EXAMPLE_LOG__LEVEL=debug \
  go run ./cmd/server -config ./config.example.yaml -addr 127.0.0.1:8080
```

#### 方式 B：无 YAML 文件，仅靠环境变量启动

省略 `-config` 即可跳过 YAML 配置层，仅凭环境变量与默认值启动：

```bash
QUAY_EXAMPLE_DATABASE__DSN="root:quay@tcp(127.0.0.1:3306)/quay?parseTime=true" \
QUAY_EXAMPLE_HTTP__ADDR="127.0.0.1:8080" \
QUAY_EXAMPLE_LOG__FORMAT="console" \
  go run ./cmd/server
```

环境变量在 `QUAY_EXAMPLE_` 前缀后用 `__` 表示嵌套层级，单下划线保留为键名的一部分。例如，`QUAY_EXAMPLE_HTTP__READ_HEADER_TIMEOUT=3s` 对应 YAML 的 `http.read_header_timeout`。

加载后，顶层 `Config.Validate()` 汇总 HTTP、日志与数据库校验错误。启动日志通过 `slog.Any("config", cfg)` 记录配置。`database.dsn` 使用 `config.Secret`，非空值在日志和 JSON 中显示为 `[REDACTED]`。

### 4. 验证 HTTP 接口与链路日志

另开一个终端执行以下请求：

```bash
# 1. 存活探针（默认返回 200 ok 且不产生访问日志噪音）
curl -i http://127.0.0.1:8080/healthz

# 2. 创建笔记（显式透传 X-Request-ID，返回 201 Created 与资源 JSON）
curl -i -X POST http://127.0.0.1:8080/api/v1/notes \
  -H "Content-Type: application/json" \
  -H "X-Request-ID: demo-req-001" \
  -d '{"title":"Hello Quay","body":"Built with Quay v1","tag":"demo"}'

# 3. 查询笔记列表（200 OK）
curl -i http://127.0.0.1:8080/api/v1/notes

# 4. 查询单条笔记（未传 X-Request-ID 时自动生成并写入响应头与访问/业务日志）
curl -i http://127.0.0.1:8080/api/v1/notes/1

# 5. 标题重复冲突（409 Conflict + 统一错误响应 {"code":"note.duplicate_title","message":"note title already exists"}）
curl -i -X POST http://127.0.0.1:8080/api/v1/notes \
  -H "Content-Type: application/json" \
  -d '{"title":"Hello Quay","body":"Duplicate title"}'

# 6. 查询不存在的记录（404 Not Found + 统一错误响应 {"code":"note.not_found","message":"note not found"}）
curl -i http://127.0.0.1:8080/api/v1/notes/9999
```

在服务端日志中可以看到：同一次请求的访问日志（`http access`）与业务日志（`note created` / `note fetched`）顶层均携带与 HTTP 响应头完全一致的 `request_id` 字段。按 `Ctrl+C` 发送 `SIGINT` 即可触发优雅关停。

### 5. 停止并清理 MySQL 8 容器

```bash
docker compose -f ../../migrate/docker-compose.mysql.yml down -v
```

## 运行端到端验收测试

1. 默认运行（未设置 `QUAY_MYSQL_DSN` 时自动跳过真实 MySQL 8 测试，仍执行配置、HTTP、优雅关停及 `log`/`errs` 独立调用方隔离测试）：

```bash
go test -count=1 -race -v ./...
```

2. 配合本地 MySQL 8 容器运行包含真实迁移命令的完整端到端测试（每个测试自动创建并清理独立 schema）：

```bash
docker compose -f ../../migrate/docker-compose.mysql.yml up -d --wait
QUAY_MYSQL_DSN="root:quay@tcp(127.0.0.1:3306)/quay?parseTime=true" go test -count=1 -race -v ./...
docker compose -f ../../migrate/docker-compose.mysql.yml down -v
```
