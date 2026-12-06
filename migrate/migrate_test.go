package migrate_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"io"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/yuqianzhong/quay/migrate"
)

//go:embed testdata/*.sql
var embeddedMigrations embed.FS

func validSQLFS() fs.FS {
	return fstest.MapFS{
		"00001_create_users.sql": {
			Data: []byte("-- +goose Up\nCREATE TABLE users (id BIGINT PRIMARY KEY);\n-- +goose Down\nDROP TABLE users;\n"),
		},
	}
}

func TestNewValidation(t *testing.T) {
	t.Parallel()

	dummyDB := &sql.DB{}

	tests := []struct {
		name    string
		db      *sql.DB
		dialect migrate.Dialect
		fsys    fs.FS
		wantErr error
	}{
		{
			name:    "nil db rejected",
			db:      nil,
			dialect: migrate.DialectMySQL,
			fsys:    validSQLFS(),
		},
		{
			name:    "empty dialect rejected",
			db:      dummyDB,
			dialect: "",
			fsys:    validSQLFS(),
		},
		{
			name:    "whitespace dialect rejected",
			db:      dummyDB,
			dialect: "   ",
			fsys:    validSQLFS(),
		},
		{
			name:    "unsupported dialect rejected",
			db:      dummyDB,
			dialect: migrate.Dialect("not-a-real-dialect"),
			fsys:    validSQLFS(),
		},
		{
			name:    "nil fs rejected",
			db:      dummyDB,
			dialect: migrate.DialectMySQL,
			fsys:    nil,
		},
		{
			name:    "empty fs returns ErrNoMigrations",
			db:      dummyDB,
			dialect: migrate.DialectMySQL,
			fsys:    fstest.MapFS{},
			wantErr: migrate.ErrNoMigrations,
		},
		{
			name:    "versioned go migration file rejected",
			db:      dummyDB,
			dialect: migrate.DialectMySQL,
			fsys: fstest.MapFS{
				"00001_init.sql": {Data: []byte("-- +goose Up\nSELECT 1;\n")},
				"00002_code.go":  {Data: []byte("package migrations\n")},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m, err := migrate.New(tc.db, tc.dialect, tc.fsys)
			if err == nil {
				t.Fatalf("expected error, got migrator %#v", m)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("got error %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewAcceptsEmbedFSAndIgnoresGlobalGooseRegistry(t *testing.T) {
	t.Cleanup(goose.ResetGlobalMigrations)
	goose.AddNamedMigrationContext(
		"00001_global_conflict.go",
		func(context.Context, *sql.Tx) error { return nil },
		nil,
	)

	subFS, err := fs.Sub(embeddedMigrations, "testdata")
	if err != nil {
		t.Fatalf("fs.Sub failed: %v", err)
	}

	m, err := migrate.New(&sql.DB{}, migrate.DialectMySQL, subFS)
	if err != nil {
		t.Fatalf("migrate.New failed with embed.FS and populated global registry: %v", err)
	}
	if m == nil {
		t.Fatal("expected non-nil Migrator")
	}
}

func TestNewOptions(t *testing.T) {
	t.Parallel()

	dummyDB := &sql.DB{}

	tableLocker, err := lock.NewMySQLTableLocker()
	if err != nil {
		t.Fatalf("NewMySQLTableLocker failed: %v", err)
	}
	sessionLocker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		t.Fatalf("NewPostgresSessionLocker failed: %v", err)
	}

	t.Run("valid options accepted", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			opts []migrate.Option
		}{
			{
				name: "custom table name",
				opts: []migrate.Option{migrate.WithTableName("quay_migrations")},
			},
			{
				name: "schema qualified table name",
				opts: []migrate.Option{migrate.WithTableName("app.quay_migrations")},
			},
			{
				name: "allow out of order explicit false",
				opts: []migrate.Option{migrate.WithAllowOutOfOrder(false)},
			},
			{
				name: "allow out of order explicit true",
				opts: []migrate.Option{migrate.WithAllowOutOfOrder(true)},
			},
			{
				name: "goose table locker",
				opts: []migrate.Option{migrate.WithLocker(tableLocker)},
			},
			{
				name: "goose session locker",
				opts: []migrate.Option{migrate.WithSessionLocker(sessionLocker)},
			},
			{
				name: "combined table name out-of-order and locker",
				opts: []migrate.Option{
					migrate.WithTableName("custom_versions"),
					migrate.WithAllowOutOfOrder(false),
					migrate.WithLocker(tableLocker),
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				m, err := migrate.New(dummyDB, migrate.DialectMySQL, validSQLFS(), tc.opts...)
				if err != nil {
					t.Fatalf("migrate.New failed: %v", err)
				}
				if m == nil {
					t.Fatal("expected non-nil Migrator")
				}
			})
		}
	})

	t.Run("invalid options rejected", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			opts []migrate.Option
		}{
			{
				name: "empty table name",
				opts: []migrate.Option{migrate.WithTableName("")},
			},
			{
				name: "whitespace table name",
				opts: []migrate.Option{migrate.WithTableName("   ")},
			},
			{
				name: "table name with SQL injection characters",
				opts: []migrate.Option{migrate.WithTableName("goose_db_version; DROP TABLE users")},
			},
			{
				name: "table name starting with digit",
				opts: []migrate.Option{migrate.WithTableName("1_migrations")},
			},
			{
				name: "table name with empty schema segment",
				opts: []migrate.Option{migrate.WithTableName(".migrations")},
			},
			{
				name: "table name with too many dot segments",
				opts: []migrate.Option{migrate.WithTableName("a.b.c")},
			},
			{
				name: "nil locker",
				opts: []migrate.Option{migrate.WithLocker(nil)},
			},
			{
				name: "nil session locker",
				opts: []migrate.Option{migrate.WithSessionLocker(nil)},
			},
			{
				name: "conflicting locker and session locker",
				opts: []migrate.Option{
					migrate.WithLocker(tableLocker),
					migrate.WithSessionLocker(sessionLocker),
				},
			},
			{
				name: "duplicate locker",
				opts: []migrate.Option{
					migrate.WithLocker(tableLocker),
					migrate.WithLocker(tableLocker),
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				m, err := migrate.New(dummyDB, migrate.DialectMySQL, validSQLFS(), tc.opts...)
				if err == nil {
					t.Fatalf("expected error, got migrator %#v", m)
				}
			})
		}
	})
}

func TestMigratorOperationSurfaceAndDownToValidation(t *testing.T) {
	t.Parallel()

	m, err := migrate.New(&sql.DB{}, migrate.DialectMySQL, validSQLFS())
	if err != nil {
		t.Fatalf("migrate.New failed: %v", err)
	}

	type migratorAPI interface {
		Up(context.Context) ([]migrate.Result, error)
		Status(context.Context) ([]migrate.Status, error)
		Down(context.Context) (*migrate.Result, error)
		DownTo(context.Context, int64) ([]migrate.Result, error)
	}
	var _ migratorAPI = m

	if _, ok := reflect.TypeFor[*migrate.Migrator]().MethodByName("Reset"); ok {
		t.Fatal("Migrator must not expose parameterless Reset method")
	}

	if _, err := m.DownTo(context.Background(), -1); err == nil {
		t.Fatal("expected error for negative DownTo target version")
	}

	sparseFS := fstest.MapFS{
		"00010_first.sql": {
			Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n"),
		},
		"00030_second.sql": {
			Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n"),
		},
		"00050_third.sql": {
			Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n"),
		},
	}
	sparseMigrator, err := migrate.New(&sql.DB{}, migrate.DialectMySQL, sparseFS)
	if err != nil {
		t.Fatalf("migrate.New failed for sparseFS: %v", err)
	}
	if _, err := sparseMigrator.DownTo(context.Background(), 20); !errors.Is(err, goose.ErrVersionNotFound) {
		t.Fatalf("DownTo(20) error = %v, want ErrVersionNotFound", err)
	}
	if _, err := sparseMigrator.DownTo(context.Background(), 99); !errors.Is(err, goose.ErrVersionNotFound) {
		t.Fatalf("DownTo(99) error = %v, want ErrVersionNotFound", err)
	}
}

func TestMigrationErrorAndResultStatusContracts(t *testing.T) {
	t.Parallel()

	cause := errors.New("syntax error near 'BROKEN'")
	applied := []migrate.Result{
		{
			Version:   1,
			Filename:  "00001_create_users.sql",
			Direction: migrate.DirectionUp,
			Duration:  12 * time.Millisecond,
		},
	}

	var err error = &migrate.MigrationError{
		Version:   2,
		Filename:  "00002_broken.sql",
		Direction: migrate.DirectionUp,
		Applied:   applied,
		Err:       cause,
	}

	migErr, ok := errors.AsType[*migrate.MigrationError](err)
	if !ok {
		t.Fatalf("errors.AsType failed for %T", err)
	}
	if migErr.Version != 2 {
		t.Fatalf("got version %d, want 2", migErr.Version)
	}
	if migErr.Filename != "00002_broken.sql" {
		t.Fatalf("got filename %q, want %q", migErr.Filename, "00002_broken.sql")
	}
	if len(migErr.Applied) != 1 || migErr.Applied[0].Version != 1 {
		t.Fatalf("unexpected applied slice: %+v", migErr.Applied)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("errors.Is did not match underlying cause")
	}
	msg := err.Error()
	if !strings.Contains(msg, "2") || !strings.Contains(msg, "00002_broken.sql") || !strings.Contains(msg, cause.Error()) {
		t.Fatalf("MigrationError.Error() = %q, want version, filename, and cause", msg)
	}

	now := time.Now().UTC()
	st := migrate.Status{
		Version:   1,
		Filename:  "00001_create_users.sql",
		State:     migrate.StateApplied,
		AppliedAt: now,
	}
	if st.Version != 1 || st.Filename != "00001_create_users.sql" || st.State != migrate.StateApplied || !st.AppliedAt.Equal(now) {
		t.Fatalf("unexpected Status value: %+v", st)
	}
}

type failingTableLocker struct {
	unlockErr error
}

func (l failingTableLocker) Lock(context.Context, *sql.DB) error {
	return nil
}

func (l failingTableLocker) Unlock(context.Context, *sql.DB) error {
	return l.unlockErr
}

type failingSessionLocker struct {
	unlockErr error
}

func (l failingSessionLocker) SessionLock(context.Context, *sql.Conn) error {
	return nil
}

func (l failingSessionLocker) SessionUnlock(context.Context, *sql.Conn) error {
	return l.unlockErr
}

type memVersionRow struct {
	version   int64
	appliedAt time.Time
}

type memSQLiteState struct {
	mu           sync.Mutex
	tableCreated bool
	rows         []memVersionRow
}

type memSQLiteConnector struct {
	state *memSQLiteState
}

func newMemSQLiteDB(t *testing.T) *sql.DB {
	t.Helper()
	db := sql.OpenDB(&memSQLiteConnector{state: &memSQLiteState{}})
	t.Cleanup(func() {
		_ = db.Close()
	})
	return db
}

func (c *memSQLiteConnector) Connect(context.Context) (driver.Conn, error) {
	return &memSQLiteConn{state: c.state}, nil
}

func (c *memSQLiteConnector) Driver() driver.Driver {
	return memSQLiteDriver{}
}

type memSQLiteDriver struct{}

func (memSQLiteDriver) Open(string) (driver.Conn, error) {
	return nil, errors.ErrUnsupported
}

type memSQLiteConn struct {
	state *memSQLiteState
}

func (c *memSQLiteConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.ErrUnsupported
}

func (c *memSQLiteConn) Close() error {
	return nil
}

func (c *memSQLiteConn) Begin() (driver.Tx, error) {
	return memSQLiteTx{}, nil
}

func (c *memSQLiteConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return memSQLiteTx{}, nil
}

func (c *memSQLiteConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	q := strings.TrimSpace(query)
	upper := strings.ToUpper(q)

	if strings.Contains(upper, "FAIL_MIGRATION") {
		return nil, errors.New("simulated migration sql failure")
	}

	c.state.mu.Lock()
	defer c.state.mu.Unlock()

	switch {
	case strings.HasPrefix(upper, "CREATE TABLE GOOSE_DB_VERSION"):
		c.state.tableCreated = true
	case strings.HasPrefix(upper, "INSERT INTO GOOSE_DB_VERSION"):
		ver, _ := args[0].Value.(int64)
		c.state.rows = append(c.state.rows, memVersionRow{
			version:   ver,
			appliedAt: time.Now().UTC(),
		})
	case strings.HasPrefix(upper, "DELETE FROM GOOSE_DB_VERSION"):
		ver, _ := args[0].Value.(int64)
		kept := c.state.rows[:0]
		for _, r := range c.state.rows {
			if r.version != ver {
				kept = append(kept, r)
			}
		}
		c.state.rows = kept
	}
	return driver.RowsAffected(1), nil
}

func (c *memSQLiteConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	upper := strings.ToUpper(strings.TrimSpace(query))

	c.state.mu.Lock()
	defer c.state.mu.Unlock()

	if !c.state.tableCreated {
		return nil, errors.New("no such table: goose_db_version")
	}

	switch {
	case strings.HasPrefix(upper, "SELECT TSTAMP, IS_APPLIED FROM GOOSE_DB_VERSION"):
		ver, _ := args[0].Value.(int64)
		for _, row := range slices.Backward(c.state.rows) {
			if row.version == ver {
				return &memRows{
					cols: []string{"tstamp", "is_applied"},
					data: [][]driver.Value{{row.appliedAt, true}},
				}, nil
			}
		}
		return &memRows{cols: []string{"tstamp", "is_applied"}}, nil
	case strings.HasPrefix(upper, "SELECT VERSION_ID, IS_APPLIED FROM GOOSE_DB_VERSION"):
		data := make([][]driver.Value, 0, len(c.state.rows))
		for _, row := range slices.Backward(c.state.rows) {
			data = append(data, []driver.Value{row.version, true})
		}
		return &memRows{cols: []string{"version_id", "is_applied"}, data: data}, nil
	case strings.HasPrefix(upper, "SELECT MAX(VERSION_ID) FROM GOOSE_DB_VERSION"):
		if len(c.state.rows) == 0 {
			return &memRows{cols: []string{"max"}, data: [][]driver.Value{{nil}}}, nil
		}
		maxVer := c.state.rows[0].version
		for _, r := range c.state.rows[1:] {
			if r.version > maxVer {
				maxVer = r.version
			}
		}
		return &memRows{cols: []string{"max"}, data: [][]driver.Value{{maxVer}}}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

type memSQLiteTx struct{}

func (memSQLiteTx) Commit() error {
	return nil
}

func (memSQLiteTx) Rollback() error {
	return nil
}

type memRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *memRows) Columns() []string {
	return r.cols
}

func (r *memRows) Close() error {
	return nil
}

func (r *memRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func threeStepSQLFS() fs.FS {
	return fstest.MapFS{
		"00001_first.sql": {
			Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n"),
		},
		"00002_second.sql": {
			Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n"),
		},
		"00003_third.sql": {
			Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n"),
		},
	}
}

func TestPreservesCommittedResultsWhenUnlockFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	unlockErr := errors.New("simulated unlock failure")

	t.Run("table locker preserves Up Down and DownTo results", func(t *testing.T) {
		t.Parallel()

		db := newMemSQLiteDB(t)
		m, err := migrate.New(
			db,
			migrate.DialectSQLite3,
			threeStepSQLFS(),
			migrate.WithLocker(failingTableLocker{unlockErr: unlockErr}),
		)
		if err != nil {
			t.Fatalf("migrate.New failed: %v", err)
		}

		applied, err := m.Up(ctx)
		if !errors.Is(err, unlockErr) {
			t.Fatalf("Up error = %v, want %v", err, unlockErr)
		}
		if len(applied) != 3 {
			t.Fatalf("Up returned %d results on unlock error, want 3: %+v", len(applied), applied)
		}

		downOne, err := m.Down(ctx)
		if !errors.Is(err, unlockErr) {
			t.Fatalf("Down error = %v, want %v", err, unlockErr)
		}
		if downOne == nil || downOne.Version != 3 || downOne.Filename != "00003_third.sql" || downOne.Direction != migrate.DirectionDown {
			t.Fatalf("Down returned %+v on unlock error, want committed version 3 down result", downOne)
		}

		observer, err := migrate.New(db, migrate.DialectSQLite3, threeStepSQLFS())
		if err != nil {
			t.Fatalf("observer migrate.New failed: %v", err)
		}
		statuses, err := observer.Status(ctx)
		if err != nil {
			t.Fatalf("Status after Down failed: %v", err)
		}
		if statuses[0].State != migrate.StateApplied || statuses[1].State != migrate.StateApplied || statuses[2].State != migrate.StatePending {
			t.Fatalf("unexpected statuses after single-step Down: %+v", statuses)
		}

		downTo, err := m.DownTo(ctx, 1)
		if !errors.Is(err, unlockErr) {
			t.Fatalf("DownTo(1) error = %v, want %v", err, unlockErr)
		}
		if len(downTo) != 1 || downTo[0].Version != 2 {
			t.Fatalf("DownTo(1) returned %+v on unlock error, want version 2", downTo)
		}

		downAll, err := m.DownTo(ctx, 0)
		if !errors.Is(err, unlockErr) {
			t.Fatalf("DownTo(0) error = %v, want %v", err, unlockErr)
		}
		if len(downAll) != 1 || downAll[0].Version != 1 {
			t.Fatalf("DownTo(0) returned %+v on unlock error, want version 1", downAll)
		}

		noneRes, err := m.Down(ctx)
		if noneRes != nil {
			t.Fatalf("Down on empty state returned %+v, want nil", noneRes)
		}
		if !errors.Is(err, migrate.ErrNoNextVersion) || !errors.Is(err, unlockErr) {
			t.Fatalf("Down on empty state error = %v, want both ErrNoNextVersion and unlockErr", err)
		}
	})

	t.Run("session locker preserves single-step Down result", func(t *testing.T) {
		t.Parallel()

		db := newMemSQLiteDB(t)
		m, err := migrate.New(
			db,
			migrate.DialectSQLite3,
			threeStepSQLFS(),
			migrate.WithSessionLocker(failingSessionLocker{unlockErr: unlockErr}),
		)
		if err != nil {
			t.Fatalf("migrate.New failed: %v", err)
		}

		applied, err := m.Up(ctx)
		if !errors.Is(err, unlockErr) || len(applied) != 3 {
			t.Fatalf("Up = (%+v, %v), want 3 results and unlockErr", applied, err)
		}

		downOne, err := m.Down(ctx)
		if !errors.Is(err, unlockErr) {
			t.Fatalf("Down error = %v, want %v", err, unlockErr)
		}
		if downOne == nil || downOne.Version != 3 || downOne.Filename != "00003_third.sql" {
			t.Fatalf("Down returned %+v on session unlock error, want version 3", downOne)
		}
	})

	t.Run("Down joins MigrationError and unlockErr when SQL and unlock both fail", func(t *testing.T) {
		t.Parallel()

		db := newMemSQLiteDB(t)
		fsys := fstest.MapFS{
			"00001_broken_down.sql": {
				Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nFAIL_MIGRATION;\n"),
			},
		}
		m, err := migrate.New(
			db,
			migrate.DialectSQLite3,
			fsys,
			migrate.WithLocker(failingTableLocker{unlockErr: unlockErr}),
		)
		if err != nil {
			t.Fatalf("migrate.New failed: %v", err)
		}
		if _, err := m.Up(ctx); !errors.Is(err, unlockErr) {
			t.Fatalf("Up error = %v, want unlockErr", err)
		}

		res, err := m.Down(ctx)
		if res != nil {
			t.Fatalf("failed Down returned %+v, want nil", res)
		}
		migErr, ok := errors.AsType[*migrate.MigrationError](err)
		if !ok || migErr.Version != 1 || migErr.Filename != "00001_broken_down.sql" {
			t.Fatalf("Down error = %v, want *MigrationError for version 1", err)
		}
		if !errors.Is(err, unlockErr) {
			t.Fatalf("Down error = %v, want joined unlockErr", err)
		}
	})
}
