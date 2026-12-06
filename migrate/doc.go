// Package migrate 提供基于 Goose v3 的无全局状态 SQL 数据库迁移封装。
//
// 调用方自行提供 *sql.DB 连接池、目标数据库方言与 SQL 迁移文件系统（如 embed.FS
// 或 fs.Sub）。本包不引入任何具体的 database/sql 驱动，并刻意与 HTTP 服务启动路径
// 解耦，以便由显式部署任务执行数据库迁移。
package migrate
