package httpservice_test

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yuqianzhong/quay/config"
	"github.com/yuqianzhong/quay/examples/httpservice"
)

func TestLoadExampleConfigFile(t *testing.T) {
	if _, err := httpservice.LoadConfig("config.example.yaml", nil); err != nil {
		t.Fatalf("LoadConfig(config.example.yaml): %v", err)
	}
}

func TestConfigFourLayerOverridePrecedence(t *testing.T) {
	yamlPath := filepath.Join(t.TempDir(), "config.yaml")
	yamlContent := `
http:
  addr: "127.0.0.1:8081"
  enable_healthz_log: true
  read_timeout: "20s"
log:
  service: "yaml-notes"
  level: "warn"
  format: "text"
database:
  dsn: "root:yamlpass@tcp(127.0.0.1:3306)/yaml_db?parseTime=true"
  max_open_conns: 24
  max_idle_conns: 8
`
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write yaml config: %v", err)
	}

	t.Setenv("QUAY_EXAMPLE_HTTP__ADDR", "127.0.0.1:8082")
	t.Setenv("QUAY_EXAMPLE_HTTP__ENABLE_HEALTHZ_LOG", "false")
	t.Setenv("QUAY_EXAMPLE_HTTP__TRUSTED_PROXIES", "10.0.0.0/8,172.16.0.0/12")
	t.Setenv("QUAY_EXAMPLE_LOG__LEVEL", "debug")

	overrides := map[string]any{
		"http.addr":               "127.0.0.1:19090",
		"database.max_idle_conns": 0,
	}

	cfg, err := httpservice.LoadConfig(yamlPath, overrides)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.HTTP.Addr != "127.0.0.1:19090" {
		t.Fatalf("HTTP.Addr = %q, want %q (override layer)", cfg.HTTP.Addr, "127.0.0.1:19090")
	}
	if cfg.HTTP.EnableHealthzLog {
		t.Fatal("HTTP.EnableHealthzLog = true, want false (explicit zero-value env override)")
	}
	if cfg.HTTP.ReadTimeout != 20*time.Second {
		t.Fatalf("HTTP.ReadTimeout = %v, want 20s (YAML layer)", cfg.HTTP.ReadTimeout)
	}
	if cfg.HTTP.ShutdownTimeout != 15*time.Second {
		t.Fatalf("HTTP.ShutdownTimeout = %v, want 15s (default layer)", cfg.HTTP.ShutdownTimeout)
	}
	wantProxies := []string{"10.0.0.0/8", "172.16.0.0/12"}
	if !slices.Equal(cfg.HTTP.TrustedProxies, wantProxies) {
		t.Fatalf("HTTP.TrustedProxies = %v, want %v (env slice layer)", cfg.HTTP.TrustedProxies, wantProxies)
	}
	if cfg.Log.Service != "yaml-notes" {
		t.Fatalf("Log.Service = %q, want %q (YAML layer)", cfg.Log.Service, "yaml-notes")
	}
	if cfg.Log.Level != "debug" {
		t.Fatalf("Log.Level = %q, want %q (env layer)", cfg.Log.Level, "debug")
	}
	if cfg.Log.Format != "text" {
		t.Fatalf("Log.Format = %q, want %q (YAML layer)", cfg.Log.Format, "text")
	}
	if cfg.Database.MaxOpenConns != 24 {
		t.Fatalf("Database.MaxOpenConns = %d, want 24 (YAML layer)", cfg.Database.MaxOpenConns)
	}
	if cfg.Database.MaxIdleConns != 0 {
		t.Fatalf("Database.MaxIdleConns = %d, want 0 (explicit zero-value override layer)", cfg.Database.MaxIdleConns)
	}
}

func TestConfigEnvOnlyStartupWithoutYAMLFile(t *testing.T) {
	const rawDSN = "root:envpass@tcp(127.0.0.1:3306)/quay?parseTime=true"
	t.Setenv("QUAY_EXAMPLE_DATABASE__DSN", rawDSN)
	t.Setenv("QUAY_EXAMPLE_HTTP__ADDR", "127.0.0.1:0")
	t.Setenv("QUAY_EXAMPLE_LOG__LEVEL", "info")
	t.Setenv("QUAY_EXAMPLE_LOG__FORMAT", "json")

	cfg, err := httpservice.LoadConfig("", nil)
	if err != nil {
		t.Fatalf("env-only LoadConfig failed: %v", err)
	}
	if cfg.HTTP.Addr != "127.0.0.1:0" {
		t.Fatalf("HTTP.Addr = %q, want %q", cfg.HTTP.Addr, "127.0.0.1:0")
	}
	if cfg.Log.Service != "quay-example" {
		t.Fatalf("Log.Service = %q, want default %q", cfg.Log.Service, "quay-example")
	}
	if cfg.Database.DSN.Value() != rawDSN {
		t.Fatal("Database.DSN.Value() did not preserve the environment DSN")
	}
	if cfg.Database.MaxOpenConns != 10 {
		t.Fatalf("Database.MaxOpenConns = %d, want default 10", cfg.Database.MaxOpenConns)
	}

	missingPath := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	if _, err := httpservice.LoadConfig(missingPath, nil); err == nil {
		t.Fatal("expected error when explicit YAML path does not exist, got nil")
	} else if !strings.Contains(err.Error(), missingPath) {
		t.Fatalf("expected missing file error to contain path %q, got %q", missingPath, err.Error())
	}
}

func TestConfigValidateAggregatesChildErrors(t *testing.T) {
	cfg := httpservice.DefaultConfig()
	cfg.HTTP.Addr = ""
	cfg.Log.Level = "verbose"
	cfg.Database.MaxIdleConns = cfg.Database.MaxOpenConns + 1
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted invalid HTTP, log and database configurations")
	}
	for _, field := range []string{"addr", "log level", "max_idle_conns"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("Validate error missing %q: %v", field, err)
		}
	}
}

func TestConfigValidatesDatabaseLimits(t *testing.T) {
	cfg := httpservice.DefaultConfig()
	cfg.Database = httpservice.DatabaseConfig{
		DSN:             "   ",
		MaxOpenConns:    0,
		MaxIdleConns:    -1,
		ConnMaxLifetime: -time.Second,
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted invalid database settings")
	}
	for _, field := range []string{"dsn", "max_open_conns", "max_idle_conns", "conn_max_lifetime"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("Validate error missing %q: %v", field, err)
		}
	}

	_, err = httpservice.LoadConfig("", map[string]any{
		"database.dsn":               "/db",
		"database.max_open_conns":    1,
		"database.max_idle_conns":    0,
		"database.conn_max_lifetime": "0s",
	})
	if err != nil {
		t.Fatalf("LoadConfig rejected valid database settings: %v", err)
	}
}

func TestOpenMySQLReportsInvalidDSN(t *testing.T) {
	cfg := httpservice.DefaultConfig().Database
	cfg.DSN = "/db?timeout=sample-duration"
	db, err := httpservice.OpenMySQL(t.Context(), cfg)
	if db != nil {
		_ = db.Close()
		t.Fatal("OpenMySQL returned a connection pool for an invalid DSN")
	}
	if err == nil || !strings.Contains(err.Error(), "dsn") || strings.Contains(err.Error(), "sample-duration") {
		t.Fatal("OpenMySQL should report an invalid DSN without including its contents")
	}
}

func TestLoadConfigRejectsInvalidSettings(t *testing.T) {
	t.Run("unknown YAML key fails decode", func(t *testing.T) {
		yamlPath := filepath.Join(t.TempDir(), "bad.yaml")
		yamlContent := "database:\n  dsn: \"root:pass@tcp(127.0.0.1:3306)/quay?parseTime=true\"\nunknown_section:\n  flag: true\n"
		if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		_, err := httpservice.LoadConfig(yamlPath, nil)
		if err == nil {
			t.Fatal("expected error for unknown YAML key, got nil")
		}
		if !strings.Contains(err.Error(), "unknown_section") {
			t.Fatalf("missing unknown YAML key in error: %v", err)
		}
	})

	t.Run("unknown prefixed env var fails decode", func(t *testing.T) {
		t.Setenv("QUAY_EXAMPLE_DATABASE__DSN", "root:pass@tcp(127.0.0.1:3306)/quay?parseTime=true")
		t.Setenv("QUAY_EXAMPLE_NO_SUCH_KEY", "123")

		_, err := httpservice.LoadConfig("", nil)
		if err == nil {
			t.Fatal("expected error for unknown prefixed env var, got nil")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "no_such_key") {
			t.Fatalf("missing unknown environment key in error: %v", err)
		}
	})

	t.Run("missing DSN fails validation", func(t *testing.T) {
		_, err := httpservice.LoadConfig("", map[string]any{"database.dsn": ""})
		if err == nil || !strings.Contains(err.Error(), "dsn") {
			t.Fatalf("expected missing DSN error, got %v", err)
		}
	})

	t.Run("sensitive custom validation error redacts raw DSN", func(t *testing.T) {
		const badSecretDSN = "root:UltraSecretToken88@tcp(127.0.0.1:3306)/quay?parseTime=invalid_bool"
		t.Setenv("QUAY_EXAMPLE_DATABASE__DSN", badSecretDSN)

		_, err := httpservice.LoadConfig("", nil)
		if err == nil {
			t.Fatal("expected custom validation error for malformed DSN, got nil")
		}
		if !strings.Contains(err.Error(), "dsn") {
			t.Fatalf("expected invalid DSN error, got %v", err)
		}
		errMsg := err.Error()
		if strings.Contains(errMsg, "UltraSecretToken88") || strings.Contains(errMsg, badSecretDSN) {
			t.Fatalf("sensitive DSN leaked in custom validation error: %s", errMsg)
		}
	})
}

func TestConfigRedactsDatabaseDSN(t *testing.T) {
	const password = "ExampleSecretPass42"
	dsn := "notes:" + password + "@unix(" + filepath.Join(t.TempDir(), "missing.sock") + ")/notes"
	t.Setenv("QUAY_EXAMPLE_DATABASE__DSN", dsn)

	cfg, err := httpservice.LoadConfig("", nil)
	if err != nil {
		t.Fatal(err)
	}
	durationMarshaler := json.WithMarshalers(json.MarshalToFunc(func(enc *jsontext.Encoder, d time.Duration) error {
		return enc.WriteToken(jsontext.String(d.String()))
	}))
	data, err := json.Marshal(cfg, durationMarshaler)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(password)) || !bytes.Contains(data, []byte(`"dsn":"[REDACTED]"`)) {
		t.Errorf("unexpected DSN in configuration JSON: %s", data)
	}

	bin := filepath.Join(t.TempDir(), "server")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./cmd/server").CombinedOutput(); err != nil {
		t.Fatalf("build server: %v\n%s", err, out)
	}
	for _, tc := range []struct{ format, message string }{
		{"json", `"msg":"config loaded"`},
		{"text", `msg="config loaded"`},
		{"console", " config loaded "},
	} {
		t.Run(tc.format, func(t *testing.T) {
			t.Setenv("QUAY_EXAMPLE_LOG__FORMAT", tc.format)
			out, err := exec.CommandContext(t.Context(), bin).CombinedOutput()
			if err == nil || !bytes.Contains(out, []byte(tc.message)) {
				t.Fatalf("expected startup log before connection to missing socket failed: %v\n%s", err, out)
			}
			if bytes.Contains(out, []byte(password)) || !bytes.Contains(out, []byte(config.RedactedValue)) {
				t.Errorf("unexpected DSN in server output: %s", out)
			}
		})
	}
}
