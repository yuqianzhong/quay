package httpservice_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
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

	t.Setenv("QUAY_EXAMPLE_HTTP_ADDR", "127.0.0.1:8082")
	t.Setenv("QUAY_EXAMPLE_HTTP_ENABLE_HEALTHZ_LOG", "false")
	t.Setenv("QUAY_EXAMPLE_HTTP_TRUSTED_PROXIES", "10.0.0.0/8, 172.16.0.0/12")
	t.Setenv("QUAY_EXAMPLE_LOG_LEVEL", "debug")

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
	t.Setenv("QUAY_EXAMPLE_DATABASE_DSN", "root:envpass@tcp(127.0.0.1:3306)/quay?parseTime=true")
	t.Setenv("QUAY_EXAMPLE_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("QUAY_EXAMPLE_LOG_LEVEL", "info")
	t.Setenv("QUAY_EXAMPLE_LOG_FORMAT", "json")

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

func TestConfigInvalidErrorsAndSensitiveFieldRedaction(t *testing.T) {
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
		if cfgErr, ok := errors.AsType[*config.Error](err); !ok || cfgErr.Stage != config.StageDecode {
			t.Fatalf("expected *config.Error at StageDecode, got %T: %v", err, err)
		}
	})

	t.Run("unknown prefixed env var fails decode", func(t *testing.T) {
		t.Setenv("QUAY_EXAMPLE_DATABASE_DSN", "root:pass@tcp(127.0.0.1:3306)/quay?parseTime=true")
		t.Setenv("QUAY_EXAMPLE_NO_SUCH_KEY", "123")

		_, err := httpservice.LoadConfig("", nil)
		if err == nil {
			t.Fatal("expected error for unknown prefixed env var, got nil")
		}
		if cfgErr, ok := errors.AsType[*config.Error](err); !ok || cfgErr.Stage != config.StageDecode {
			t.Fatalf("expected *config.Error at StageDecode, got %T: %v", err, err)
		}
	})

	t.Run("sensitive tag validation error redacts raw value", func(t *testing.T) {
		const rawShortDSN = "sec:p1"
		t.Setenv("QUAY_EXAMPLE_DATABASE_DSN", rawShortDSN)

		_, err := httpservice.LoadConfig("", nil)
		if err == nil {
			t.Fatal("expected validation error for short database.dsn, got nil")
		}
		cfgErr, ok := errors.AsType[*config.Error](err)
		if !ok || cfgErr.Stage != config.StageTagValidate {
			t.Fatalf("expected *config.Error at StageTagValidate, got %T: %v", err, err)
		}
		if len(cfgErr.Errors) != 1 {
			t.Fatalf("expected 1 field error, got %d: %v", len(cfgErr.Errors), cfgErr)
		}
		fe := cfgErr.Errors[0]
		if fe.Field != "database.dsn" || !fe.Sensitive {
			t.Fatalf("unexpected field error metadata: %+v", fe)
		}
		if fe.Source.Layer != config.LayerEnv || fe.Source.Key != "QUAY_EXAMPLE_DATABASE_DSN" {
			t.Fatalf("unexpected source attribution: %+v", fe.Source)
		}
		errMsg := err.Error()
		if strings.Contains(errMsg, rawShortDSN) {
			t.Fatalf("sensitive value leaked in validation error: %s", errMsg)
		}
		if !strings.Contains(errMsg, config.RedactedValue) {
			t.Fatalf("expected %q marker in validation error: %s", config.RedactedValue, errMsg)
		}
	})

	t.Run("sensitive custom validation error redacts raw DSN", func(t *testing.T) {
		const badSecretDSN = "root:UltraSecretToken88@tcp(127.0.0.1:3306)/quay?parseTime=invalid_bool"
		t.Setenv("QUAY_EXAMPLE_DATABASE_DSN", badSecretDSN)

		_, err := httpservice.LoadConfig("", nil)
		if err == nil {
			t.Fatal("expected custom validation error for malformed DSN, got nil")
		}
		if cfgErr, ok := errors.AsType[*config.Error](err); !ok || cfgErr.Stage != config.StageCustomValidate {
			t.Fatalf("expected *config.Error at StageCustomValidate, got %T: %v", err, err)
		}
		errMsg := err.Error()
		if strings.Contains(errMsg, "UltraSecretToken88") || strings.Contains(errMsg, badSecretDSN) {
			t.Fatalf("sensitive DSN leaked in custom validation error: %s", errMsg)
		}
	})

	t.Run("config snapshot redacts sensitive fields in JSON and slog", func(t *testing.T) {
		const rawDSN = "root:SnapSecretPass42@tcp(127.0.0.1:3306)/quay?parseTime=true"
		t.Setenv("QUAY_EXAMPLE_DATABASE_DSN", rawDSN)

		cfg, err := httpservice.LoadConfig("", nil)
		if err != nil {
			t.Fatalf("LoadConfig failed: %v", err)
		}

		snap, err := config.NewSnapshot(cfg)
		if err != nil {
			t.Fatalf("NewSnapshot failed: %v", err)
		}

		jsonBytes, err := json.Marshal(snap)
		if err != nil {
			t.Fatalf("marshal snapshot: %v", err)
		}
		jsonStr := string(jsonBytes)
		if strings.Contains(jsonStr, rawDSN) || strings.Contains(jsonStr, "SnapSecretPass42") {
			t.Fatalf("sensitive value leaked in snapshot JSON: %s", jsonStr)
		}
		if !strings.Contains(jsonStr, config.RedactedValue) {
			t.Fatalf("expected %q in snapshot JSON: %s", config.RedactedValue, jsonStr)
		}

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
		logger.Info("config loaded", slog.Any("config", snap))
		logLine := logBuf.String()
		if strings.Contains(logLine, rawDSN) || strings.Contains(logLine, "SnapSecretPass42") {
			t.Fatalf("sensitive value leaked in slog output: %s", logLine)
		}
		if !strings.Contains(logLine, config.RedactedValue) {
			t.Fatalf("expected %q in slog output: %s", config.RedactedValue, logLine)
		}
	})
}
