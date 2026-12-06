package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"
)

// Dialect 标识 Goose 支持的目标 SQL 数据库方言。
type Dialect = goose.Dialect

// Goose 支持的常见数据库方言。
const (
	DialectMySQL    Dialect = database.DialectMySQL
	DialectPostgres Dialect = database.DialectPostgres
	DialectSQLite3  Dialect = database.DialectSQLite3
	DialectMSSQL    Dialect = database.DialectMSSQL
	DialectTiDB     Dialect = database.DialectTiDB
)

// DefaultTableName 是默认用于记录已应用迁移版本的表名。
const DefaultTableName = goose.DefaultTablename

// ErrNoMigrations 在 fsys 中未找到任何 SQL 迁移文件时由 New 返回。
var ErrNoMigrations = goose.ErrNoMigrations

// ErrNoNextVersion 在没有可回滚的已应用迁移时由 Down 返回。
var ErrNoNextVersion = goose.ErrNoNextVersion

// State 表示某条 SQL 迁移处于待应用还是已应用状态。
type State string

const (
	// StatePending 表示迁移文件存在但尚未应用到数据库。
	StatePending State = State(goose.StatePending)
	// StateApplied 表示迁移已应用到数据库。
	StateApplied State = State(goose.StateApplied)
)

// Direction 表示迁移的执行方向。
type Direction string

const (
	// DirectionUp 表示正向应用迁移。
	DirectionUp Direction = "up"
	// DirectionDown 表示回滚已应用的迁移。
	DirectionDown Direction = "down"
)

// Result 描述单条已应用或已回滚的 SQL 迁移结果。
type Result struct {
	Version   int64
	Filename  string
	Direction Direction
	Duration  time.Duration
	Empty     bool
}

// Status 描述单条 SQL 迁移的当前状态。
type Status struct {
	Version   int64
	Filename  string
	State     State
	AppliedAt time.Time
}

// Migrator 针对调用方管理的 *sql.DB 执行显式 SQL schema 迁移。
// Migrator 不持有任何全局状态，可安全并发使用。
type Migrator struct {
	provider *goose.Provider
}

// New 构造基于 Goose v3 NewProvider 的无全局状态、仅支持 SQL 的 Migrator。
//
// 调用方保留对 db 的所有权，负责引入对应的 database/sql 驱动并关闭连接池。
func New(db *sql.DB, dialect Dialect, fsys fs.FS, opts ...Option) (*Migrator, error) {
	if db == nil {
		return nil, errors.New("migrate: db must not be nil")
	}
	if strings.TrimSpace(string(dialect)) == "" {
		return nil, errors.New("migrate: dialect must not be empty")
	}
	if fsys == nil {
		return nil, errors.New("migrate: migration filesystem must not be nil")
	}

	cfg := config{
		allowOutOfOrder: false,
		tableName:       DefaultTableName,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&cfg); err != nil {
			return nil, err
		}
	}

	providerOpts := []goose.ProviderOption{
		goose.WithDisableGlobalRegistry(true),
		goose.WithAllowOutofOrder(cfg.allowOutOfOrder),
		goose.WithTableName(cfg.tableName),
		goose.WithLogger(goose.NopLogger()),
	}
	if cfg.locker != nil {
		providerOpts = append(providerOpts, goose.WithLocker(unlockCaptureLocker{inner: cfg.locker}))
	}
	if cfg.sessionLocker != nil {
		providerOpts = append(providerOpts, goose.WithSessionLocker(unlockCaptureSessionLocker{inner: cfg.sessionLocker}))
	}

	provider, err := goose.NewProvider(dialect, db, fsys, providerOpts...)
	if err != nil {
		return nil, fmt.Errorf("migrate: create provider: %w", err)
	}

	for _, src := range provider.ListSources() {
		if src.Type != goose.TypeSQL {
			return nil, fmt.Errorf("migrate: unsupported non-SQL migration %q (type %q)", src.Path, src.Type)
		}
	}

	return &Migrator{provider: provider}, nil
}

// Up 按版本号升序应用所有待执行的 SQL 迁移。
// 若不存在待应用迁移，Up 返回空切片与 nil 错误。
// 若中途某条迁移失败，Up 返回已应用的迁移结果以及标识失败版本与文件名的 *MigrationError。
func (m *Migrator) Up(ctx context.Context) ([]Result, error) {
	if ctx == nil {
		return nil, errors.New("migrate: context must not be nil")
	}
	res, err := m.provider.Up(ctx)
	if err != nil {
		return m.wrapMigrationError(DirectionUp, res, err)
	}
	return convertResults(res), nil
}

// Status 按顺序返回所有 SQL 迁移及其应用状态和应用时间。
func (m *Migrator) Status(ctx context.Context) ([]Status, error) {
	if ctx == nil {
		return nil, errors.New("migrate: context must not be nil")
	}
	statuses, err := m.provider.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(statuses))
	for _, s := range statuses {
		item := Status{
			State:     State(s.State),
			AppliedAt: s.AppliedAt,
		}
		if s.Source != nil {
			item.Version = s.Source.Version
			item.Filename = s.Source.Path
		}
		out = append(out, item)
	}
	return out, nil
}

// Down 回滚最近已应用的单条 SQL 迁移。
// 若没有任何已应用的迁移，Down 返回 ErrNoNextVersion。
func (m *Migrator) Down(ctx context.Context) (*Result, error) {
	if ctx == nil {
		return nil, errors.New("migrate: context must not be nil")
	}
	var unlockErr error
	downCtx := context.WithValue(ctx, deferUnlockErrKey{}, &unlockErr)
	res, err := m.provider.Down(downCtx)
	if err != nil {
		_, wrapped := m.wrapMigrationError(DirectionDown, nil, err)
		if unlockErr != nil {
			wrapped = errors.Join(wrapped, unlockErr)
		}
		if res != nil {
			r := convertResult(res)
			return &r, wrapped
		}
		return nil, wrapped
	}
	r := convertResult(res)
	if unlockErr != nil {
		return &r, unlockErr
	}
	return &r, nil
}

// DownTo 将已应用的 SQL 迁移回滚至指定 version（不含该版本）。
// version 必须为非负数：传入 0 表示显式回滚全部已应用迁移；非零值必须对应迁移文件系统中的已定义版本。
func (m *Migrator) DownTo(ctx context.Context, version int64) ([]Result, error) {
	if ctx == nil {
		return nil, errors.New("migrate: context must not be nil")
	}
	if version < 0 {
		return nil, fmt.Errorf("migrate: target version must be non-negative: %d", version)
	}
	if version > 0 && !m.hasSourceVersion(version) {
		return nil, fmt.Errorf("migrate: target version %d: %w", version, goose.ErrVersionNotFound)
	}
	res, err := m.provider.DownTo(ctx, version)
	if err != nil {
		return m.wrapMigrationError(DirectionDown, res, err)
	}
	return convertResults(res), nil
}

func (m *Migrator) hasSourceVersion(version int64) bool {
	for _, src := range m.provider.ListSources() {
		if src.Version == version {
			return true
		}
	}
	return false
}

func convertResult(r *goose.MigrationResult) Result {
	if r == nil {
		return Result{}
	}
	out := Result{
		Direction: Direction(r.Direction),
		Duration:  r.Duration,
		Empty:     r.Empty,
	}
	if r.Source != nil {
		out.Version = r.Source.Version
		out.Filename = r.Source.Path
	}
	return out
}

func convertResults(in []*goose.MigrationResult) []Result {
	if len(in) == 0 {
		return nil
	}
	out := make([]Result, 0, len(in))
	for _, r := range in {
		out = append(out, convertResult(r))
	}
	return out
}

type deferUnlockErrKey struct{}

type unlockCaptureLocker struct {
	inner lock.Locker
}

func (l unlockCaptureLocker) Lock(ctx context.Context, db *sql.DB) error {
	return l.inner.Lock(ctx, db)
}

func (l unlockCaptureLocker) Unlock(ctx context.Context, db *sql.DB) error {
	err := l.inner.Unlock(ctx, db)
	if err != nil {
		if slot, ok := ctx.Value(deferUnlockErrKey{}).(*error); ok {
			*slot = err
			return nil
		}
	}
	return err
}

type unlockCaptureSessionLocker struct {
	inner lock.SessionLocker
}

func (l unlockCaptureSessionLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	return l.inner.SessionLock(ctx, conn)
}

func (l unlockCaptureSessionLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	err := l.inner.SessionUnlock(ctx, conn)
	if err != nil {
		if slot, ok := ctx.Value(deferUnlockErrKey{}).(*error); ok {
			*slot = err
			return nil
		}
	}
	return err
}
