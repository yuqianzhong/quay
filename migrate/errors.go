package migrate

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/pressly/goose/v3"
)

// MigrationError 在 Up、Down 或 DownTo 执行特定 SQL 迁移失败时返回。
// 调用方可通过 errors.As 检查 Version、Filename 与 Applied，以定位失败的迁移文件与版本。
type MigrationError struct {
	Version   int64
	Filename  string
	Direction Direction
	Applied   []Result
	Err       error
}

// Error 实现 error 接口。
func (e *MigrationError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Direction != "" {
		return fmt.Sprintf("migrate %s failed at version %d (%s): %v", e.Direction, e.Version, e.Filename, e.Err)
	}
	return fmt.Sprintf("migrate failed at version %d (%s): %v", e.Version, e.Filename, e.Err)
}

// Unwrap 返回导致迁移失败的底层原始错误。
func (e *MigrationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// wrapMigrationError 将 Goose 的部分执行失败或准备阶段失败转换为结构化的 *MigrationError，
// 携带失败的版本号、文件名以及已成功应用的迁移结果；其他错误（如锁释放失败）也会保留已提交的结果。
func (m *Migrator) wrapMigrationError(direction Direction, results []*goose.MigrationResult, err error) ([]Result, error) {
	if err == nil {
		return convertResults(results), nil
	}

	if partial, ok := errors.AsType[*goose.PartialError](err); ok {
		applied := convertResults(partial.Applied)
		if len(applied) == 0 && len(results) > 0 {
			applied = convertResults(results)
		}
		migErr := &MigrationError{
			Direction: direction,
			Applied:   applied,
			Err:       partial.Err,
		}
		if migErr.Err == nil {
			migErr.Err = err
		}
		if partial.Failed != nil {
			if partial.Failed.Direction != "" {
				migErr.Direction = Direction(partial.Failed.Direction)
			}
			if partial.Failed.Source != nil {
				migErr.Version = partial.Failed.Source.Version
				migErr.Filename = partial.Failed.Source.Path
			}
		}
		return applied, migErr
	}

	if version, ok := parsePrepareFailureVersion(err.Error()); ok {
		return convertResults(results), &MigrationError{
			Version:   version,
			Filename:  m.filenameForVersion(version),
			Direction: direction,
			Err:       err,
		}
	}

	return convertResults(results), err
}

func (m *Migrator) filenameForVersion(version int64) string {
	for _, src := range m.provider.ListSources() {
		if src.Version == version {
			return src.Path
		}
	}
	return ""
}

// parsePrepareFailureVersion 从 Goose 的 prepareMigration 错误前缀
// "failed to prepare migration (type:sql,version:<N>): ..." 中提取版本号。
func parsePrepareFailureVersion(msg string) (int64, bool) {
	const prefix = "failed to prepare migration (type:sql,version:"
	_, rest, ok := strings.Cut(msg, prefix)
	if !ok {
		return 0, false
	}
	end := strings.IndexByte(rest, ')')
	if end <= 0 {
		return 0, false
	}
	v, err := strconv.ParseInt(rest[:end], 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
