# migrate

`migrate` 是基于 Goose v3 `NewProvider` 的无全局状态 SQL 数据库迁移封装：

- 仅支持 SQL 迁移文件（禁用 Goose 全局注册表），支持 `embed.FS` 与 `fs.Sub`
- 主库不引入任何具体 `database/sql` 驱动，由调用方管理驱动注册与 `*sql.DB` 生命周期
- 显式提供 `Up`、`Status`、单步 `Down` 与目标版本 `DownTo`，刻意不提供无参 `Reset`
- 默认禁用乱序迁移（`AllowOutOfOrder = false`），支持通过 `WithTableName` 覆写记录表名（默认 `goose_db_version`），以及透传 `WithLocker` / `WithSessionLocker`
- 不耦合 HTTP 服务启动路径，推荐由独立部署任务或命令行子命令执行迁移

## 单元测试

在仓库根目录执行：

```bash
go test -race -v ./migrate/...
```

## MySQL 8 本地集成测试

集成测试位于独立子模块 `migrate/mysqltest/`，从而保证仓库根 `go.mod` 不引入 MySQL 驱动依赖。测试由环境变量 `QUAY_MYSQL_DSN` 门控，未设置时自动跳过。

1. 启动本地 MySQL 8 容器：

```bash
docker compose -f migrate/docker-compose.mysql.yml up -d --wait
```

2. 运行 MySQL 8 集成测试（每个测试用例会自动创建并清理独立 schema）：

```bash
cd migrate/mysqltest
QUAY_MYSQL_DSN="root:quay@tcp(127.0.0.1:3306)/quay?parseTime=true" go test -v ./...
```

3. 测试完成后停止并清理容器：

```bash
docker compose -f migrate/docker-compose.mysql.yml down -v
```
