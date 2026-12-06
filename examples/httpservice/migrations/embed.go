// Package migrations 嵌入示例服务使用的 Goose SQL 数据库迁移脚本。
package migrations

import (
	"embed"
	"io/fs"
)

//go:embed *.sql
var embeddedFiles embed.FS

// FS 返回包含全部内置 SQL 迁移文件的只读文件系统。
func FS() fs.FS {
	return embeddedFiles
}
