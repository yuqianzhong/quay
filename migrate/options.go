package migrate

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pressly/goose/v3/lock"
)

// Option 用于配置由 New 创建的 Migrator。
type Option func(*config) error

type config struct {
	allowOutOfOrder bool
	tableName       string
	locker          lock.Locker
	sessionLocker   lock.SessionLocker
}

// WithAllowOutOfOrder 控制是否允许执行版本号低于已应用迁移的缺失迁移。
//
// 默认禁用乱序迁移（false）。
func WithAllowOutOfOrder(allow bool) Option {
	return func(c *config) error {
		c.allowOutOfOrder = allow
		return nil
	}
}

// WithTableName 覆写用于记录已应用迁移版本的表名。
// 默认表名为 DefaultTableName（"goose_db_version"）。
//
// 表名必须是合法的 SQL 标识符或带 schema 前缀的标识符（例如 "schema_migrations" 或 "app.schema_migrations"）。
func WithTableName(name string) Option {
	return func(c *config) error {
		if !isValidTableName(name) {
			return fmt.Errorf("migrate: invalid table name %q", name)
		}
		c.tableName = name
		return nil
	}
}

// WithLocker 配置 Goose 的 lock.Locker（如 lock.NewMySQLTableLocker），
// 用于串行化并发迁移执行。不可与 WithSessionLocker 同时使用。
func WithLocker(locker lock.Locker) Option {
	return func(c *config) error {
		if locker == nil {
			return errors.New("migrate: locker must not be nil")
		}
		if c.locker != nil {
			return errors.New("migrate: locker already configured")
		}
		if c.sessionLocker != nil {
			return errors.New("migrate: cannot use both WithLocker and WithSessionLocker")
		}
		c.locker = locker
		return nil
	}
}

// WithSessionLocker 配置 Goose 的 lock.SessionLocker（如 lock.NewPostgresSessionLocker），
// 用于串行化并发迁移执行。不可与 WithLocker 同时使用。
func WithSessionLocker(locker lock.SessionLocker) Option {
	return func(c *config) error {
		if locker == nil {
			return errors.New("migrate: session locker must not be nil")
		}
		if c.sessionLocker != nil {
			return errors.New("migrate: session locker already configured")
		}
		if c.locker != nil {
			return errors.New("migrate: cannot use both WithLocker and WithSessionLocker")
		}
		c.sessionLocker = locker
		return nil
	}
}

func isValidTableName(name string) bool {
	if name == "" {
		return false
	}
	parts := strings.Split(name, ".")
	if len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if !isValidSQLIdent(part) {
			return false
		}
	}
	return true
}

func isValidSQLIdent(ident string) bool {
	if ident == "" {
		return false
	}
	for i := 0; i < len(ident); i++ {
		ch := ident[i]
		isLetter := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 {
			if !isLetter {
				return false
			}
		} else if !isLetter && !isDigit {
			return false
		}
	}
	return true
}
