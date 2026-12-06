package mysqltest_test

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/pressly/goose/v3/lock"

	"github.com/yuqianzhong/quay/migrate"
)

//go:embed testdata/*.sql
var embeddedMigrations embed.FS

var dbSeq atomic.Uint64

func embeddedSQLFS(t *testing.T) fs.FS {
	t.Helper()
	sub, err := fs.Sub(embeddedMigrations, "testdata")
	if err != nil {
		t.Fatalf("fs.Sub(testdata) failed: %v", err)
	}
	return sub
}

func openIsolatedMySQLDB(t *testing.T) *sql.DB {
	t.Helper()

	rawDSN := strings.TrimSpace(os.Getenv("QUAY_MYSQL_DSN"))
	if rawDSN == "" {
		t.Skip("QUAY_MYSQL_DSN is not set; skipping MySQL 8 integration test")
	}

	adminCfg, err := mysql.ParseDSN(rawDSN)
	if err != nil {
		t.Fatalf("parse QUAY_MYSQL_DSN: %v", err)
	}
	adminCfg.ParseTime = true
	adminCfg.DBName = ""

	adminDB, err := sql.Open("mysql", adminCfg.FormatDSN())
	if err != nil {
		t.Fatalf("open MySQL admin connection: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping MySQL server: %v", err)
	}

	schemaName := fmt.Sprintf("quay_migrate_test_%d_%d", time.Now().UnixNano(), dbSeq.Add(1))
	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE `"+schemaName+"`"); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create isolated schema %s: %v", schemaName, err)
	}

	testCfg := adminCfg.Clone()
	testCfg.DBName = schemaName
	testCfg.ParseTime = true

	db, err := sql.Open("mysql", testCfg.FormatDSN())
	if err != nil {
		_, _ = adminDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+schemaName+"`")
		_ = adminDB.Close()
		t.Fatalf("open isolated schema %s: %v", schemaName, err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		_, _ = adminDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+schemaName+"`")
		_ = adminDB.Close()
		t.Fatalf("ping isolated schema %s: %v", schemaName, err)
	}

	t.Cleanup(func() {
		_ = db.Close()
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dropCancel()
		_, _ = adminDB.ExecContext(dropCtx, "DROP DATABASE IF EXISTS `"+schemaName+"`")
		_ = adminDB.Close()
	})

	return db
}

func tableExists(t *testing.T, ctx context.Context, db *sql.DB, tableName string) bool {
	t.Helper()
	var count int
	err := db.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?",
		tableName,
	).Scan(&count)
	if err != nil {
		t.Fatalf("check table %s existence: %v", tableName, err)
	}
	return count > 0
}

func TestMySQLUpIdempotentAndStatus(t *testing.T) {
	db := openIsolatedMySQLDB(t)
	ctx := context.Background()

	m, err := migrate.New(db, migrate.DialectMySQL, embeddedSQLFS(t))
	if err != nil {
		t.Fatalf("migrate.New failed: %v", err)
	}

	before, err := m.Status(ctx)
	if err != nil {
		t.Fatalf("Status before Up failed: %v", err)
	}
	wantFiles := []struct {
		version  int64
		filename string
	}{
		{1, "00001_create_users.sql"},
		{2, "00002_create_orders.sql"},
		{3, "00003_add_user_email.sql"},
	}
	if len(before) != len(wantFiles) {
		t.Fatalf("Status before Up returned %d items, want %d", len(before), len(wantFiles))
	}
	for i, want := range wantFiles {
		got := before[i]
		if got.Version != want.version || got.Filename != want.filename {
			t.Fatalf("before[%d] = (%d, %q), want (%d, %q)", i, got.Version, got.Filename, want.version, want.filename)
		}
		if got.State != migrate.StatePending {
			t.Fatalf("before[%d].State = %q, want %q", i, got.State, migrate.StatePending)
		}
		if !got.AppliedAt.IsZero() {
			t.Fatalf("before[%d].AppliedAt = %v, want zero", i, got.AppliedAt)
		}
	}

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("first Up failed: %v", err)
	}
	if len(applied) != len(wantFiles) {
		t.Fatalf("first Up applied %d migrations, want %d", len(applied), len(wantFiles))
	}
	for i, want := range wantFiles {
		got := applied[i]
		if got.Version != want.version || got.Filename != want.filename || got.Direction != migrate.DirectionUp {
			t.Fatalf("applied[%d] = %+v, want version=%d filename=%q direction=up", i, got, want.version, want.filename)
		}
	}
	if !tableExists(t, ctx, db, migrate.DefaultTableName) {
		t.Fatalf("expected default version table %q to exist", migrate.DefaultTableName)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO users (name, email) VALUES ('alice', 'alice@example.com')"); err != nil {
		t.Fatalf("insert into migrated users table failed: %v", err)
	}

	second, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("repeated Up failed: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("repeated Up applied %d migrations, want 0: %+v", len(second), second)
	}

	after, err := m.Status(ctx)
	if err != nil {
		t.Fatalf("Status after Up failed: %v", err)
	}
	if len(after) != len(wantFiles) {
		t.Fatalf("Status after Up returned %d items, want %d", len(after), len(wantFiles))
	}
	for i, want := range wantFiles {
		got := after[i]
		if got.Version != want.version || got.Filename != want.filename {
			t.Fatalf("after[%d] = (%d, %q), want (%d, %q)", i, got.Version, got.Filename, want.version, want.filename)
		}
		if got.State != migrate.StateApplied {
			t.Fatalf("after[%d].State = %q, want %q", i, got.State, migrate.StateApplied)
		}
		if got.AppliedAt.IsZero() {
			t.Fatalf("after[%d].AppliedAt is zero, want non-zero timestamp", i)
		}
	}
}

func TestMySQLUpFailureLocatesVersionAndFilename(t *testing.T) {
	db := openIsolatedMySQLDB(t)
	ctx := context.Background()

	fsys := fstest.MapFS{
		"00001_create_accounts.sql": {
			Data: []byte("-- +goose Up\nCREATE TABLE accounts (id BIGINT PRIMARY KEY);\n-- +goose Down\nDROP TABLE accounts;\n"),
		},
		"00002_broken_ddl.sql": {
			Data: []byte("-- +goose Up\nCREATE TABL broken_syntax (id BIGINT);\n-- +goose Down\nDROP TABLE IF EXISTS broken_syntax;\n"),
		},
		"00003_create_audit.sql": {
			Data: []byte("-- +goose Up\nCREATE TABLE audit (id BIGINT PRIMARY KEY);\n-- +goose Down\nDROP TABLE audit;\n"),
		},
	}

	m, err := migrate.New(db, migrate.DialectMySQL, fsys)
	if err != nil {
		t.Fatalf("migrate.New failed: %v", err)
	}

	applied, err := m.Up(ctx)
	if err == nil {
		t.Fatal("expected Up to fail on 00002_broken_ddl.sql, got nil error")
	}

	migErr, ok := errors.AsType[*migrate.MigrationError](err)
	if !ok {
		t.Fatalf("expected *migrate.MigrationError, got %T: %v", err, err)
	}
	if migErr.Version != 2 {
		t.Fatalf("migErr.Version = %d, want 2", migErr.Version)
	}
	if migErr.Filename != "00002_broken_ddl.sql" {
		t.Fatalf("migErr.Filename = %q, want %q", migErr.Filename, "00002_broken_ddl.sql")
	}
	if migErr.Direction != migrate.DirectionUp {
		t.Fatalf("migErr.Direction = %q, want %q", migErr.Direction, migrate.DirectionUp)
	}
	if migErr.Unwrap() == nil {
		t.Fatal("expected non-nil underlying error from MigrationError.Unwrap()")
	}
	if len(applied) != 1 || applied[0].Version != 1 || applied[0].Filename != "00001_create_accounts.sql" {
		t.Fatalf("returned applied results = %+v, want only version 1", applied)
	}
	if len(migErr.Applied) != 1 || migErr.Applied[0].Version != 1 {
		t.Fatalf("migErr.Applied = %+v, want only version 1", migErr.Applied)
	}

	statuses, err := m.Status(ctx)
	if err != nil {
		t.Fatalf("Status after partial failure failed: %v", err)
	}
	if len(statuses) != 3 {
		t.Fatalf("Status returned %d items, want 3", len(statuses))
	}
	if statuses[0].State != migrate.StateApplied || statuses[1].State != migrate.StatePending || statuses[2].State != migrate.StatePending {
		t.Fatalf("unexpected statuses after partial failure: %+v", statuses)
	}
}

func TestMySQLDownSingleStepAndDownTo(t *testing.T) {
	db := openIsolatedMySQLDB(t)
	ctx := context.Background()

	m, err := migrate.New(db, migrate.DialectMySQL, embeddedSQLFS(t))
	if err != nil {
		t.Fatalf("migrate.New failed: %v", err)
	}

	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("Up failed: %v", err)
	}

	downOne, err := m.Down(ctx)
	if err != nil {
		t.Fatalf("single-step Down failed: %v", err)
	}
	if downOne.Version != 3 || downOne.Filename != "00003_add_user_email.sql" || downOne.Direction != migrate.DirectionDown {
		t.Fatalf("Down returned %+v, want version 3 down", downOne)
	}

	statuses, err := m.Status(ctx)
	if err != nil {
		t.Fatalf("Status after Down failed: %v", err)
	}
	if statuses[0].State != migrate.StateApplied || statuses[1].State != migrate.StateApplied || statuses[2].State != migrate.StatePending {
		t.Fatalf("unexpected statuses after single-step Down: %+v", statuses)
	}

	if _, err := m.DownTo(ctx, 99); err == nil {
		t.Fatal("expected DownTo(99) to fail for nonexistent target version")
	}
	statusesAfterInvalidDownTo, err := m.Status(ctx)
	if err != nil {
		t.Fatalf("Status after rejected DownTo failed: %v", err)
	}
	if statusesAfterInvalidDownTo[0].State != migrate.StateApplied ||
		statusesAfterInvalidDownTo[1].State != migrate.StateApplied ||
		statusesAfterInvalidDownTo[2].State != migrate.StatePending {
		t.Fatalf("rejected DownTo(99) altered migration state: %+v", statusesAfterInvalidDownTo)
	}

	downToOne, err := m.DownTo(ctx, 1)
	if err != nil {
		t.Fatalf("DownTo(1) failed: %v", err)
	}
	if len(downToOne) != 1 || downToOne[0].Version != 2 || downToOne[0].Filename != "00002_create_orders.sql" {
		t.Fatalf("DownTo(1) returned %+v, want only version 2", downToOne)
	}
	if tableExists(t, ctx, db, "orders") {
		t.Fatal("expected orders table to be dropped after DownTo(1)")
	}
	if !tableExists(t, ctx, db, "users") {
		t.Fatal("expected users table to remain after DownTo(1)")
	}

	downToZero, err := m.DownTo(ctx, 0)
	if err != nil {
		t.Fatalf("DownTo(0) failed: %v", err)
	}
	if len(downToZero) != 1 || downToZero[0].Version != 1 || downToZero[0].Filename != "00001_create_users.sql" {
		t.Fatalf("DownTo(0) returned %+v, want only version 1", downToZero)
	}
	if tableExists(t, ctx, db, "users") {
		t.Fatal("expected users table to be dropped after DownTo(0)")
	}

	if _, err := m.Down(ctx); !errors.Is(err, migrate.ErrNoNextVersion) {
		t.Fatalf("Down on empty state returned %v, want ErrNoNextVersion", err)
	}
}

func TestMySQLDefaultOutOfOrderDisabledAndCustomTableAndLocker(t *testing.T) {
	db := openIsolatedMySQLDB(t)
	ctx := context.Background()

	const customTable = "quay_schema_versions"

	locker, err := lock.NewMySQLTableLocker(lock.WithTableName("quay_migration_lock"))
	if err != nil {
		t.Fatalf("NewMySQLTableLocker failed: %v", err)
	}

	initialFS := fstest.MapFS{
		"00001_init.sql": {
			Data: []byte("-- +goose Up\nCREATE TABLE items (id BIGINT PRIMARY KEY);\n-- +goose Down\nDROP TABLE items;\n"),
		},
		"00003_add_tags.sql": {
			Data: []byte("-- +goose Up\nCREATE TABLE tags (id BIGINT PRIMARY KEY);\n-- +goose Down\nDROP TABLE tags;\n"),
		},
	}

	m1, err := migrate.New(
		db,
		migrate.DialectMySQL,
		initialFS,
		migrate.WithTableName(customTable),
		migrate.WithLocker(locker),
	)
	if err != nil {
		t.Fatalf("migrate.New failed: %v", err)
	}
	if _, err := m1.Up(ctx); err != nil {
		t.Fatalf("Up with custom table and MySQL locker failed: %v", err)
	}

	if !tableExists(t, ctx, db, customTable) {
		t.Fatalf("expected custom version table %q to exist", customTable)
	}
	if tableExists(t, ctx, db, migrate.DefaultTableName) {
		t.Fatalf("expected default version table %q not to exist when overridden", migrate.DefaultTableName)
	}

	withMissingFS := fstest.MapFS{
		"00001_init.sql": initialFS["00001_init.sql"],
		"00002_out_of_order.sql": {
			Data: []byte("-- +goose Up\nCREATE TABLE categories (id BIGINT PRIMARY KEY);\n-- +goose Down\nDROP TABLE categories;\n"),
		},
		"00003_add_tags.sql": initialFS["00003_add_tags.sql"],
	}

	strictMigrator, err := migrate.New(
		db,
		migrate.DialectMySQL,
		withMissingFS,
		migrate.WithTableName(customTable),
	)
	if err != nil {
		t.Fatalf("migrate.New (strict) failed: %v", err)
	}
	if _, err := strictMigrator.Up(ctx); err == nil {
		t.Fatal("expected Up to reject out-of-order migration version 2 by default")
	}

	relaxedMigrator, err := migrate.New(
		db,
		migrate.DialectMySQL,
		withMissingFS,
		migrate.WithTableName(customTable),
		migrate.WithAllowOutOfOrder(true),
	)
	if err != nil {
		t.Fatalf("migrate.New (relaxed) failed: %v", err)
	}
	applied, err := relaxedMigrator.Up(ctx)
	if err != nil {
		t.Fatalf("Up with AllowOutOfOrder=true failed: %v", err)
	}
	if len(applied) != 1 || applied[0].Version != 2 || applied[0].Filename != "00002_out_of_order.sql" {
		t.Fatalf("applied = %+v, want only version 2", applied)
	}
}

type failingUnlockLocker struct {
	unlockErr error
}

func (l failingUnlockLocker) Lock(context.Context, *sql.DB) error {
	return nil
}

func (l failingUnlockLocker) Unlock(context.Context, *sql.DB) error {
	return l.unlockErr
}

func TestMySQLPreservesResultsWhenUnlockFails(t *testing.T) {
	db := openIsolatedMySQLDB(t)
	ctx := context.Background()

	unlockErr := errors.New("simulated unlock failure")
	m, err := migrate.New(
		db,
		migrate.DialectMySQL,
		embeddedSQLFS(t),
		migrate.WithLocker(failingUnlockLocker{unlockErr: unlockErr}),
	)
	if err != nil {
		t.Fatalf("migrate.New failed: %v", err)
	}

	applied, err := m.Up(ctx)
	if !errors.Is(err, unlockErr) {
		t.Fatalf("Up error = %v, want %v", err, unlockErr)
	}
	if len(applied) != 3 {
		t.Fatalf("Up returned %d results on unlock error, want 3 committed results: %+v", len(applied), applied)
	}

	downOne, err := m.Down(ctx)
	if !errors.Is(err, unlockErr) {
		t.Fatalf("Down error = %v, want %v", err, unlockErr)
	}
	if downOne == nil || downOne.Version != 3 {
		t.Fatalf("Down returned %+v on unlock error, want version 3", downOne)
	}

	downTo, err := m.DownTo(ctx, 1)
	if !errors.Is(err, unlockErr) {
		t.Fatalf("DownTo(1) error = %v, want %v", err, unlockErr)
	}
	if len(downTo) != 1 || downTo[0].Version != 2 {
		t.Fatalf("DownTo(1) returned %+v on unlock error, want version 2", downTo)
	}
}
