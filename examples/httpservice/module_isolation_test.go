package httpservice_test

import (
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("locate root go.mod at %s: %v", root, err)
	}
	return root
}

func runGoCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s in %s failed: %v\n%s", strings.Join(args, " "), dir, err, string(out))
	}
	return string(out)
}

func TestRootModuleHasNoDatabaseDriverAndExampleIsIndependentSubmodule(t *testing.T) {
	root := repoRootDir(t)

	rootGoModBytes, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("read root go.mod: %v", err)
	}
	rootGoMod := string(rootGoModBytes)
	if !strings.Contains(rootGoMod, "module github.com/yuqianzhong/quay") {
		t.Fatalf("unexpected root go.mod:\n%s", rootGoMod)
	}

	rootDepsOutput := runGoCommand(t, root, "list", "-deps", "./...")
	rootDeps := strings.FieldsFunc(rootDepsOutput, func(r rune) bool { return r == '\n' || r == '\r' })

	forbiddenDrivers := []string{
		"github.com/go-sql-driver/mysql",
		"github.com/lib/pq",
		"github.com/jackc/pgx",
		"github.com/mattn/go-sqlite3",
		"modernc.org/sqlite",
		"github.com/microsoft/go-mssqldb",
		"github.com/denisenkom/go-mssqldb",
		"github.com/sijms/go-ora",
	}
	for _, driver := range forbiddenDrivers {
		if strings.Contains(rootGoMod, driver) {
			t.Fatalf("root go.mod must not require database driver %q", driver)
		}
		for _, dep := range rootDeps {
			if strings.HasPrefix(dep, driver) {
				t.Fatalf("root module packages must not import database driver %q (found %q)", driver, dep)
			}
		}
	}

	exampleDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	exampleModOutput := runGoCommand(t, exampleDir, "list", "-m")
	if got := strings.TrimSpace(exampleModOutput); got != "github.com/yuqianzhong/quay/examples/httpservice" {
		t.Fatalf("example module path = %q, want %q", got, "github.com/yuqianzhong/quay/examples/httpservice")
	}

	exampleGoModBytes, err := os.ReadFile(filepath.Join(exampleDir, "go.mod"))
	if err != nil {
		t.Fatalf("read example go.mod: %v", err)
	}
	exampleGoMod := string(exampleGoModBytes)
	if !strings.Contains(exampleGoMod, "github.com/go-sql-driver/mysql") {
		t.Fatalf("expected example go.mod to require github.com/go-sql-driver/mysql, got:\n%s", exampleGoMod)
	}
	if !strings.Contains(exampleGoMod, "github.com/yuqianzhong/quay") {
		t.Fatalf("expected example go.mod to require github.com/yuqianzhong/quay, got:\n%s", exampleGoMod)
	}
}

func TestStandaloneCallerImportingOnlyLog(t *testing.T) {
	root := repoRootDir(t)
	dir := t.TempDir()

	goMod := "module example.com/standalone-log\n\n" +
		"go 1.27\n\n" +
		"require github.com/yuqianzhong/quay v0.0.0\n\n" +
		"replace github.com/yuqianzhong/quay => " + root + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	mainSrc := `package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/yuqianzhong/quay/log"
)

func main() {
	var buf bytes.Buffer
	h := log.NewContextHandler(slog.NewJSONHandler(&buf, nil))
	logger := slog.New(h).With(slog.String("service", "standalone-log"))
	ctx := log.WithRequestID(context.Background(), "req-isolated-log-1")
	ctx = log.WithClientIP(ctx, "203.0.113.10")
	logger.InfoContext(ctx, "isolated log ok")

	opts := log.NewOptions()
	opts.Service = "standalone-log"
	opts.Format = "json"
	if err := opts.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Print(buf.String())
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	assertCleanDeps(t, dir, "example.com/standalone-log", "github.com/yuqianzhong/quay/log")

	output := runGoCommand(t, dir, "run", ".")
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &rec); err != nil {
		t.Fatalf("unmarshal standalone log output %q: %v", output, err)
	}
	if rec["msg"] != "isolated log ok" {
		t.Fatalf("msg = %v, want %q", rec["msg"], "isolated log ok")
	}
	if rec["request_id"] != "req-isolated-log-1" {
		t.Fatalf("request_id = %v, want %q", rec["request_id"], "req-isolated-log-1")
	}
	if rec["client_ip"] != "203.0.113.10" {
		t.Fatalf("client_ip = %v, want %q", rec["client_ip"], "203.0.113.10")
	}
	if rec["service"] != "standalone-log" {
		t.Fatalf("service = %v, want %q", rec["service"], "standalone-log")
	}
}

func TestStandaloneCallerImportingOnlyErrs(t *testing.T) {
	root := repoRootDir(t)
	dir := t.TempDir()

	goMod := "module example.com/standalone-errs\n\n" +
		"go 1.27\n\n" +
		"require github.com/yuqianzhong/quay v0.0.0\n\n" +
		"replace github.com/yuqianzhong/quay => " + root + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	mainSrc := `package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/yuqianzhong/quay/errs"
)

var errItemMissing = errs.New("item.not_found", errs.NotFound, "item not found")

func main() {
	wrapped := fmt.Errorf("lookup: %w", errItemMissing.Wrap(errors.New("row absent")))
	if !errors.Is(wrapped, errItemMissing) {
		fmt.Fprintln(os.Stderr, "errors.Is failed")
		os.Exit(1)
	}
	bizErr, ok := errs.From(wrapped)
	if !ok || bizErr.Code() != "item.not_found" || bizErr.Kind() != errs.NotFound {
		fmt.Fprintln(os.Stderr, "errs.From mismatch")
		os.Exit(1)
	}
	fmt.Printf("code=%s kind=%s msg=%s\n", bizErr.Code(), bizErr.Kind(), bizErr.Message())
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	assertCleanDeps(t, dir, "example.com/standalone-errs", "github.com/yuqianzhong/quay/errs")

	output := strings.TrimSpace(runGoCommand(t, dir, "run", "."))
	want := "code=item.not_found kind=not_found msg=item not found"
	if output != want {
		t.Fatalf("standalone errs output = %q, want %q", output, want)
	}
}

func assertCleanDeps(t *testing.T, dir string, allowedNonStd ...string) {
	t.Helper()

	allowed := make(map[string]struct{}, len(allowedNonStd))
	for _, pkg := range allowedNonStd {
		allowed[pkg] = struct{}{}
	}

	forbiddenSubstrings := []string{
		"github.com/go-chi/chi",
		"github.com/knadh/koanf",
		"github.com/pressly/goose",
		"github.com/go-playground/validator",
		"github.com/go-sql-driver/mysql",
		"github.com/lib/pq",
		"github.com/jackc/pgx",
		"sqlite",
		"mssqldb",
	}

	out := runGoCommand(t, dir, "list", "-f", "{{.ImportPath}} {{.Standard}}", "-deps", ".")
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		importPath, stdFlag := fields[0], fields[1]
		for _, forbidden := range forbiddenSubstrings {
			if strings.Contains(importPath, forbidden) {
				t.Fatalf("unexpected transitive dependency %q (forbidden %q)", importPath, forbidden)
			}
		}
		if stdFlag == "false" {
			if _, ok := allowed[importPath]; !ok {
				t.Fatalf("unexpected non-standard transitive dependency %q; allowed: %v", importPath, allowedNonStd)
			}
		}
	}
}
