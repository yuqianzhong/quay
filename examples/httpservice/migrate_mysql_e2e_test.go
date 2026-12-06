package httpservice_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/yuqianzhong/quay/config"
	"github.com/yuqianzhong/quay/examples/httpservice"
	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/migrate"
)

var mysqlSchemaSeq atomic.Uint64

func TestRunMigrateCommandArgumentValidation(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name string
		args []string
	}{
		{name: "missing subcommand", args: nil},
		{name: "unsupported reset subcommand", args: []string{"reset"}},
		{name: "down-to missing version", args: []string{"down-to"}},
		{name: "down-to negative version", args: []string{"down-to", "-1"}},
		{name: "down-to non-integer version", args: []string{"down-to", "abc"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if err := httpservice.RunMigrateCommand(ctx, tc.args, &stdout, &stderr); err == nil {
				t.Fatalf("expected error for args %v, got nil", tc.args)
			}
		})
	}

	t.Run("explicit empty or whitespace -dsn stops instead of falling back to env", func(t *testing.T) {
		t.Setenv("QUAY_EXAMPLE_DATABASE__DSN", "root:quay@tcp(127.0.0.1:3306)/quay?parseTime=true")
		for _, flagVal := range []string{"", "   "} {
			var stdout, stderr bytes.Buffer
			err := httpservice.RunMigrateCommand(ctx, []string{"-dsn", flagVal, "status"}, &stdout, &stderr)
			if err == nil {
				t.Fatalf("expected error for explicit -dsn %q, got nil", flagVal)
			}
			if !strings.Contains(err.Error(), "-dsn") {
				t.Fatalf("expected -dsn error, got: %v", err)
			}
		}
	})

	t.Run("whitespace-only DSN from env is rejected before opening connection", func(t *testing.T) {
		t.Setenv("QUAY_EXAMPLE_DATABASE__DSN", "          ")
		var stdout, stderr bytes.Buffer
		err := httpservice.RunMigrateCommand(ctx, []string{"status"}, &stdout, &stderr)
		if err == nil {
			t.Fatal("expected error for whitespace-only env DSN, got nil")
		}
		if !strings.Contains(err.Error(), "dsn") {
			t.Fatalf("expected dsn error, got: %v", err)
		}
	})
}

func openIsolatedMySQLSchema(t *testing.T) (dsn string, db *sql.DB) {
	t.Helper()

	rawDSN := strings.TrimSpace(os.Getenv("QUAY_MYSQL_DSN"))
	if rawDSN == "" {
		t.Skip("QUAY_MYSQL_DSN is not set; skipping MySQL 8 E2E test")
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

	schemaName := fmt.Sprintf("quay_example_e2e_%d_%d", time.Now().UnixNano(), mysqlSchemaSeq.Add(1))
	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE `"+schemaName+"`"); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create isolated schema %s: %v", schemaName, err)
	}

	testCfg := adminCfg.Clone()
	testCfg.DBName = schemaName
	testCfg.ParseTime = true
	dsn = testCfg.FormatDSN()

	db, err = sql.Open("mysql", dsn)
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

	return dsn, db
}

func buildMigrateBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "quay-migrate")
	cmd := exec.Command("go", "build", "-o", binPath, "./cmd/migrate")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build ./cmd/migrate failed: %v\n%s", err, string(out))
	}
	return binPath
}

func execMigrateBinary(t *testing.T, binPath string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mysqlTableExists(t *testing.T, db *sql.DB, tableName string) bool {
	t.Helper()
	var count int
	err := db.QueryRow(
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?",
		tableName,
	).Scan(&count)
	if err != nil {
		t.Fatalf("check table %s existence: %v", tableName, err)
	}
	return count > 0
}

func mysqlColumnExists(t *testing.T, db *sql.DB, tableName, columnName string) bool {
	t.Helper()
	var count int
	err := db.QueryRow(
		"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?",
		tableName,
		columnName,
	).Scan(&count)
	if err != nil {
		t.Fatalf("check column %s.%s existence: %v", tableName, columnName, err)
	}
	return count > 0
}

func TestMySQLStandaloneMigrateCommandLifecycleAndHTTPService(t *testing.T) {
	dsn, db := openIsolatedMySQLSchema(t)
	binPath := buildMigrateBinary(t)

	statusBefore, err := execMigrateBinary(t, binPath, "-dsn", dsn, "status")
	if err != nil {
		t.Fatalf("status before up failed: %v\n%s", err, statusBefore)
	}
	if !strings.Contains(statusBefore, "00001_create_notes.sql") ||
		!strings.Contains(statusBefore, "00002_add_notes_tag.sql") ||
		!strings.Contains(statusBefore, "pending") {
		t.Fatalf("unexpected status before up:\n%s", statusBefore)
	}

	upFirst, err := execMigrateBinary(t, binPath, "-dsn", dsn, "up")
	if err != nil {
		t.Fatalf("first up failed: %v\n%s", err, upFirst)
	}
	if !strings.Contains(upFirst, "00001_create_notes.sql") || !strings.Contains(upFirst, "00002_add_notes_tag.sql") {
		t.Fatalf("unexpected first up output:\n%s", upFirst)
	}
	if !mysqlTableExists(t, db, migrate.DefaultTableName) || !mysqlTableExists(t, db, "notes") {
		t.Fatal("expected goose_db_version and notes tables to exist after first up")
	}
	if !mysqlColumnExists(t, db, "notes", "tag") {
		t.Fatal("expected notes.tag column to exist after migration 2")
	}

	upSecond, err := execMigrateBinary(t, binPath, "-dsn", dsn, "up")
	if err != nil {
		t.Fatalf("repeated up failed: %v\n%s", err, upSecond)
	}
	if !strings.Contains(upSecond, "no pending migrations") {
		t.Fatalf("expected idempotent repeated up message, got:\n%s", upSecond)
	}

	statusAfter, err := execMigrateBinary(t, binPath, "-dsn", dsn, "status")
	if err != nil {
		t.Fatalf("status after up failed: %v\n%s", err, statusAfter)
	}
	if strings.Contains(statusAfter, "pending") || !strings.Contains(statusAfter, "applied") {
		t.Fatalf("expected all migrations applied in status output:\n%s", statusAfter)
	}

	appDB, err := httpservice.OpenMySQL(context.Background(), httpservice.DatabaseConfig{
		DSN:             config.Secret(dsn),
		MaxOpenConns:    5,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
	})
	if err != nil {
		t.Fatalf("OpenMySQL failed: %v", err)
	}
	t.Cleanup(func() { _ = appDB.Close() })

	ts := startTestHTTPServer(t, httpservice.NewMySQLNoteStore(appDB), nil)
	client := &http.Client{Timeout: 5 * time.Second}

	createResp, err := client.Post(
		ts.baseURL+"/api/v1/notes",
		"application/json",
		bytes.NewBufferString(`{"title":"MySQL Persisted","body":"Verified on MySQL 8","tag":"db"}`),
	)
	if err != nil {
		t.Fatalf("POST /api/v1/notes on MySQL failed: %v", err)
	}
	defer createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/notes status = %d, want 201", createResp.StatusCode)
	}
	var created httpservice.Note
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatalf("decode created MySQL note: %v", err)
	}

	dupResp, err := client.Post(
		ts.baseURL+"/api/v1/notes",
		"application/json",
		bytes.NewBufferString(`{"title":"MySQL Persisted","body":"Duplicate title","tag":"db"}`),
	)
	if err != nil {
		t.Fatalf("duplicate POST /api/v1/notes on MySQL failed: %v", err)
	}
	defer dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate title status = %d, want 409", dupResp.StatusCode)
	}
	var dupErr httpx.ErrorResponse
	if err := json.NewDecoder(dupResp.Body).Decode(&dupErr); err != nil {
		t.Fatalf("decode duplicate error: %v", err)
	}
	if dupErr.Code != httpservice.ErrDuplicateTitle.Code() {
		t.Fatalf("duplicate error code = %d, want %d", dupErr.Code, httpservice.ErrDuplicateTitle.Code())
	}

	listResp, err := client.Get(ts.baseURL + "/api/v1/notes")
	if err != nil {
		t.Fatalf("GET /api/v1/notes on MySQL failed: %v", err)
	}
	defer listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/notes status = %d, want 200", listResp.StatusCode)
	}
	var listed []httpservice.Note
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		t.Fatalf("decode listed MySQL notes: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != created.ID || listed[0].Tag != "db" {
		t.Fatalf("unexpected listed notes from MySQL: %+v", listed)
	}

	downOne, err := execMigrateBinary(t, binPath, "-dsn", dsn, "down")
	if err != nil {
		t.Fatalf("explicit single-step down failed: %v\n%s", err, downOne)
	}
	if !strings.Contains(downOne, "00002_add_notes_tag.sql") {
		t.Fatalf("unexpected single-step down output:\n%s", downOne)
	}
	if mysqlColumnExists(t, db, "notes", "tag") {
		t.Fatal("expected notes.tag column to be dropped after single-step down")
	}

	statusAfterDown, err := execMigrateBinary(t, binPath, "-dsn", dsn, "status")
	if err != nil {
		t.Fatalf("status after down failed: %v\n%s", err, statusAfterDown)
	}
	if !strings.Contains(statusAfterDown, "applied") || !strings.Contains(statusAfterDown, "pending") {
		t.Fatalf("expected version 1 applied and version 2 pending, got:\n%s", statusAfterDown)
	}

	downZero, err := execMigrateBinary(t, binPath, "-dsn", dsn, "down-to", "0")
	if err != nil {
		t.Fatalf("explicit down-to 0 failed: %v\n%s", err, downZero)
	}
	if !strings.Contains(downZero, "00001_create_notes.sql") {
		t.Fatalf("unexpected down-to 0 output:\n%s", downZero)
	}
	if mysqlTableExists(t, db, "notes") {
		t.Fatal("expected notes table to be dropped after down-to 0")
	}
}

func TestMySQLStandaloneMigrateCommandFailureLocalization(t *testing.T) {
	dsn, _ := openIsolatedMySQLSchema(t)
	binPath := buildMigrateBinary(t)

	brokenDir := t.TempDir()
	files := map[string]string{
		"00001_create_items.sql": "-- +goose Up\nCREATE TABLE items (id BIGINT PRIMARY KEY);\n-- +goose Down\nDROP TABLE items;\n",
		"00002_broken_ddl.sql":   "-- +goose Up\nCREATE TABL broken_syntax (id BIGINT);\n-- +goose Down\nDROP TABLE IF EXISTS broken_syntax;\n",
		"00003_create_audit.sql": "-- +goose Up\nCREATE TABLE audit (id BIGINT PRIMARY KEY);\n-- +goose Down\nDROP TABLE audit;\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(brokenDir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write migration file %s: %v", name, err)
		}
	}

	out, err := execMigrateBinary(t, binPath, "-dsn", dsn, "-dir", brokenDir, "up")
	if err == nil {
		t.Fatalf("expected migrate up to fail on broken DDL, got success:\n%s", out)
	}
	if !strings.Contains(out, "00002_broken_ddl.sql") || !strings.Contains(out, "2") {
		t.Fatalf("expected failure output to locate version 2 and filename 00002_broken_ddl.sql, got:\n%s", out)
	}

	statusOut, err := execMigrateBinary(t, binPath, "-dsn", dsn, "-dir", brokenDir, "status")
	if err != nil {
		t.Fatalf("status after partial failure failed: %v\n%s", err, statusOut)
	}
	lines := strings.Split(strings.TrimSpace(statusOut), "\n")
	var v1Applied, v2Pending, v3Pending bool
	for _, line := range lines {
		if strings.Contains(line, "00001_create_items.sql") && strings.Contains(line, "applied") {
			v1Applied = true
		}
		if strings.Contains(line, "00002_broken_ddl.sql") && strings.Contains(line, "pending") {
			v2Pending = true
		}
		if strings.Contains(line, "00003_create_audit.sql") && strings.Contains(line, "pending") {
			v3Pending = true
		}
	}
	if !v1Applied || !v2Pending || !v3Pending {
		t.Fatalf("unexpected status after partial failure:\n%s", statusOut)
	}
}
