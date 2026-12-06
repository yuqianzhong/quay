package config_test

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yuqianzhong/quay/config"
)

type basicConfig struct {
	Host  string `koanf:"host"`
	Port  int    `koanf:"port"`
	Debug bool   `koanf:"debug"`
}

func TestLoad_DefaultsPreservedAndIndependentInstances(t *testing.T) {
	t.Run("preserves pre-filled defaults when no layers are provided", func(t *testing.T) {
		cfg := basicConfig{
			Host:  "127.0.0.1",
			Port:  8080,
			Debug: true,
		}

		if err := config.Load(&cfg); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}

		if cfg.Host != "127.0.0.1" || cfg.Port != 8080 || !cfg.Debug {
			t.Fatalf("defaults were modified: got %+v", cfg)
		}
	})

	t.Run("sequential loads do not share global state", func(t *testing.T) {
		first := basicConfig{Host: "first", Port: 8001}
		if err := config.Load(&first, config.WithOverrides(map[string]any{
			"host": "override-first",
			"port": 9001,
		})); err != nil {
			t.Fatalf("first Load() error: %v", err)
		}

		second := basicConfig{Host: "second", Port: 8002}
		if err := config.Load(&second); err != nil {
			t.Fatalf("second Load() error: %v", err)
		}

		if first.Host != "override-first" || first.Port != 9001 {
			t.Fatalf("first config unexpected: %+v", first)
		}
		if second.Host != "second" || second.Port != 8002 {
			t.Fatalf("second config leaked state from first: %+v", second)
		}
	})

	t.Run("concurrent loads are race-free and isolated", func(t *testing.T) {
		const workers = 16
		var wg sync.WaitGroup
		wg.Add(workers)

		for i := range workers {
			go func(id int) {
				defer wg.Done()
				cfg := basicConfig{Host: "default", Port: 1000 + id}
				err := config.Load(&cfg, config.WithOverrides(map[string]any{
					"port": 2000 + id,
				}))
				if err != nil {
					t.Errorf("worker %d Load() error: %v", id, err)
					return
				}
				if cfg.Host != "default" || cfg.Port != 2000+id {
					t.Errorf("worker %d got %+v, want Host=default Port=%d", id, cfg, 2000+id)
				}
			}(i)
		}

		wg.Wait()
	})

	t.Run("rejects invalid dst", func(t *testing.T) {
		var nilPtr *basicConfig
		nonStruct := 42
		cases := []struct {
			name string
			dst  any
		}{
			{name: "nil interface", dst: nil},
			{name: "non-pointer struct", dst: basicConfig{}},
			{name: "nil struct pointer", dst: nilPtr},
			{name: "pointer to non-struct", dst: &nonStruct},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if err := config.Load(tc.dst); err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
			})
		}
	})
}

type yamlTestConfig struct {
	Service string `koanf:"service"`
	HTTP    struct {
		Host        string        `koanf:"host"`
		BindPort    int           `koanf:"bind-port"`
		ReadTimeout time.Duration `koanf:"read-timeout"`
	} `koanf:"http"`
	Tags   []string          `koanf:"tags"`
	Labels map[string]string `koanf:"labels"`
}

func TestLoad_YAMLFileLayer(t *testing.T) {
	t.Run("omitting file option skips YAML layer", func(t *testing.T) {
		cfg := yamlTestConfig{Service: "order-api"}
		cfg.HTTP.Host = "127.0.0.1"
		cfg.HTTP.BindPort = 8080

		if err := config.Load(&cfg, config.WithFile("")); err != nil {
			t.Fatalf("Load() with empty file path error: %v", err)
		}
		if cfg.Service != "order-api" || cfg.HTTP.BindPort != 8080 {
			t.Fatalf("unexpected cfg: %+v", cfg)
		}
	})

	t.Run("loads valid YAML file including nested structs, duration, slice, and map", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		content := `
service: payment-api
http:
  host: 0.0.0.0
  bind-port: 9090
  read-timeout: 15s
tags:
  - alpha
  - beta
labels:
  env: staging
  app.kubernetes.io/part-of: quay
`
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		cfg := yamlTestConfig{Service: "default-svc"}
		cfg.HTTP.Host = "127.0.0.1"
		cfg.HTTP.BindPort = 8080
		cfg.HTTP.ReadTimeout = 5 * time.Second

		if err := config.Load(&cfg, config.WithFile(path)); err != nil {
			t.Fatalf("Load() error: %v", err)
		}

		if cfg.Service != "payment-api" {
			t.Errorf("Service = %q, want %q", cfg.Service, "payment-api")
		}
		if cfg.HTTP.Host != "0.0.0.0" || cfg.HTTP.BindPort != 9090 || cfg.HTTP.ReadTimeout != 15*time.Second {
			t.Errorf("HTTP = %+v, want host=0.0.0.0 bind-port=9090 read-timeout=15s", cfg.HTTP)
		}
		if len(cfg.Tags) != 2 || cfg.Tags[0] != "alpha" || cfg.Tags[1] != "beta" {
			t.Errorf("Tags = %v, want [alpha beta]", cfg.Tags)
		}
		if cfg.Labels["env"] != "staging" || cfg.Labels["app.kubernetes.io/part-of"] != "quay" {
			t.Errorf("Labels = %v, want staging + app.kubernetes.io/part-of=quay", cfg.Labels)
		}
	})

	t.Run("empty YAML file succeeds and preserves defaults", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "empty.yaml")
		if err := os.WriteFile(path, []byte("# only comment\n"), 0o600); err != nil {
			t.Fatalf("write empty yaml: %v", err)
		}

		cfg := yamlTestConfig{Service: "keep-me"}
		if err := config.Load(&cfg, config.WithFile(path)); err != nil {
			t.Fatalf("Load() error on empty yaml: %v", err)
		}
		if cfg.Service != "keep-me" {
			t.Errorf("Service = %q, want keep-me", cfg.Service)
		}
	})

	t.Run("missing YAML file returns error containing file path", func(t *testing.T) {
		missingPath := filepath.Join(t.TempDir(), "does-not-exist.yaml")
		var cfg yamlTestConfig

		err := config.Load(&cfg, config.WithFile(missingPath))
		if err == nil {
			t.Fatal("expected error for missing YAML file, got nil")
		}
		if !strings.Contains(err.Error(), missingPath) {
			t.Fatalf("error %q does not contain file path %q", err.Error(), missingPath)
		}
	})

	t.Run("unreadable YAML path returns error containing file path", func(t *testing.T) {
		dirPath := t.TempDir()
		var cfg yamlTestConfig

		err := config.Load(&cfg, config.WithFile(dirPath))
		if err == nil {
			t.Fatal("expected error for directory path, got nil")
		}
		if !strings.Contains(err.Error(), dirPath) {
			t.Fatalf("error %q does not contain file path %q", err.Error(), dirPath)
		}
	})

	t.Run("malformed YAML returns error containing file path", func(t *testing.T) {
		dir := t.TempDir()
		badPath := filepath.Join(dir, "bad.yaml")
		if err := os.WriteFile(badPath, []byte("http:\n  bind-port: [unterminated\n"), 0o600); err != nil {
			t.Fatalf("write bad yaml: %v", err)
		}

		var cfg yamlTestConfig
		err := config.Load(&cfg, config.WithFile(badPath))
		if err == nil {
			t.Fatal("expected error for malformed YAML, got nil")
		}
		if !strings.Contains(err.Error(), badPath) {
			t.Fatalf("error %q does not contain file path %q", err.Error(), badPath)
		}
	})
}

type embeddedMeta struct {
	Environment string `koanf:"environment"`
}

type squashedTLS struct {
	Enabled bool   `koanf:"tls-enabled"`
	Cert    string `koanf:"tls-cert"`
}

type envMappingConfig struct {
	embeddedMeta `koanf:",squash"`
	TLS          squashedTLS `koanf:",squash"`

	HTTP struct {
		BindPort       int           `koanf:"bind-port"`
		ReadTimeout    time.Duration `koanf:"read-timeout"`
		MaxHeaderBytes uint64        `koanf:"max-header-bytes"`
		SampleRate     float64       `koanf:"sample-rate"`
		TrustedProxy   netip.Prefix  `koanf:"trusted-proxy"`
	} `koanf:"http"`

	Metrics *struct {
		Enabled bool   `koanf:"enabled"`
		Path    string `koanf:"metrics-path"`
	} `koanf:"metrics"`

	OptionalPort *int              `koanf:"optional-port"`
	AllowOrigins []string          `koanf:"allow-origins"`
	Labels       map[string]string `koanf:"labels"`
	Ignored      string            `koanf:"-"`
}

func TestLoad_SchemaDrivenEnvMapping(t *testing.T) {
	t.Run("derives prefixed env vars from koanf tags and parses typed values", func(t *testing.T) {
		t.Setenv("ORDER_API_ENVIRONMENT", "production")
		t.Setenv("ORDER_API_TLS_ENABLED", "true")
		t.Setenv("ORDER_API_TLS_CERT", "/etc/certs/tls.crt")
		t.Setenv("ORDER_API_HTTP_BIND_PORT", "9443")
		t.Setenv("ORDER_API_HTTP_READ_TIMEOUT", "30s")
		t.Setenv("ORDER_API_HTTP_MAX_HEADER_BYTES", "1048576")
		t.Setenv("ORDER_API_HTTP_SAMPLE_RATE", "0.25")
		t.Setenv("ORDER_API_HTTP_TRUSTED_PROXY", "10.0.0.0/8")
		t.Setenv("ORDER_API_METRICS_ENABLED", "true")
		t.Setenv("ORDER_API_METRICS_METRICS_PATH", "/prom")
		t.Setenv("ORDER_API_OPTIONAL_PORT", "7070")
		t.Setenv("ORDER_API_ALLOW_ORIGINS", " https://a.example.com , https://b.example.com,  https://c.example.com ")

		var cfg envMappingConfig
		if err := config.Load(&cfg, config.WithEnvPrefix("order-api")); err != nil {
			t.Fatalf("Load() error: %v", err)
		}

		if cfg.Environment != "production" {
			t.Errorf("Environment = %q, want production", cfg.Environment)
		}
		if !cfg.TLS.Enabled || cfg.TLS.Cert != "/etc/certs/tls.crt" {
			t.Errorf("TLS = %+v, want enabled=true cert=/etc/certs/tls.crt", cfg.TLS)
		}
		if cfg.HTTP.BindPort != 9443 {
			t.Errorf("BindPort = %d, want 9443", cfg.HTTP.BindPort)
		}
		if cfg.HTTP.ReadTimeout != 30*time.Second {
			t.Errorf("ReadTimeout = %v, want 30s", cfg.HTTP.ReadTimeout)
		}
		if cfg.HTTP.MaxHeaderBytes != 1048576 {
			t.Errorf("MaxHeaderBytes = %d, want 1048576", cfg.HTTP.MaxHeaderBytes)
		}
		if cfg.HTTP.SampleRate != 0.25 {
			t.Errorf("SampleRate = %v, want 0.25", cfg.HTTP.SampleRate)
		}
		wantPrefix := netip.MustParsePrefix("10.0.0.0/8")
		if cfg.HTTP.TrustedProxy != wantPrefix {
			t.Errorf("TrustedProxy = %v, want %v", cfg.HTTP.TrustedProxy, wantPrefix)
		}
		if cfg.Metrics == nil || !cfg.Metrics.Enabled || cfg.Metrics.Path != "/prom" {
			t.Errorf("Metrics = %+v, want enabled=true path=/prom", cfg.Metrics)
		}
		if cfg.OptionalPort == nil || *cfg.OptionalPort != 7070 {
			t.Errorf("OptionalPort = %v, want 7070", cfg.OptionalPort)
		}
		wantOrigins := []string{"https://a.example.com", "https://b.example.com", "https://c.example.com"}
		if !slices.Equal(cfg.AllowOrigins, wantOrigins) {
			t.Errorf("AllowOrigins = %#v, want %#v", cfg.AllowOrigins, wantOrigins)
		}
	})

	t.Run("works without env prefix", func(t *testing.T) {
		type unprefixedConfig struct {
			HTTP struct {
				BindPort int `koanf:"bind-port"`
			} `koanf:"http"`
		}
		t.Setenv("HTTP_BIND_PORT", "8181")

		var cfg unprefixedConfig
		if err := config.Load(&cfg); err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.HTTP.BindPort != 8181 {
			t.Errorf("BindPort = %d, want 8181", cfg.HTTP.BindPort)
		}
	})

	t.Run("empty string for string slice env var clears defaults to empty slice", func(t *testing.T) {
		t.Setenv("SLICE_TEST_ALLOW_ORIGINS", "   ")

		cfg := envMappingConfig{
			AllowOrigins: []string{"https://default.example.com"},
		}
		if err := config.Load(&cfg, config.WithEnvPrefix("slice-test")); err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.AllowOrigins == nil || len(cfg.AllowOrigins) != 0 {
			t.Fatalf("AllowOrigins = %#v, want empty non-nil slice", cfg.AllowOrigins)
		}
	})

	t.Run("map fields are populated only by YAML and explicit overrides, not env", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(yamlPath, []byte("labels:\n  region: us-east\n  tier: web\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		t.Setenv("LABELS", "region=eu-west")

		var cfg envMappingConfig
		err := config.Load(
			&cfg,
			config.WithFile(yamlPath),
			config.WithOverrides(map[string]any{
				"labels.tier": "api",
				"labels.zone": "a",
			}),
		)
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.Labels["region"] != "us-east" || cfg.Labels["tier"] != "api" || cfg.Labels["zone"] != "a" {
			t.Fatalf("Labels = %#v, want region=us-east tier=api zone=a", cfg.Labels)
		}
	})

	t.Run("invalid env value returns error naming env var", func(t *testing.T) {
		cases := []struct {
			name   string
			envKey string
			envVal string
		}{
			{name: "bad int", envKey: "BAD_VAL_HTTP_BIND_PORT", envVal: "not-a-port"},
			{name: "bad duration", envKey: "BAD_VAL_HTTP_READ_TIMEOUT", envVal: "five-seconds"},
			{name: "bad bool", envKey: "BAD_VAL_TLS_ENABLED", envVal: "not-a-bool"},
			{name: "bad uint", envKey: "BAD_VAL_HTTP_MAX_HEADER_BYTES", envVal: "-1"},
			{name: "bad float", envKey: "BAD_VAL_HTTP_SAMPLE_RATE", envVal: "abc"},
			{name: "bad text unmarshaler", envKey: "BAD_VAL_HTTP_TRUSTED_PROXY", envVal: "not-a-cidr"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv(tc.envKey, tc.envVal)
				var cfg envMappingConfig
				err := config.Load(&cfg, config.WithEnvPrefix("bad-val"))
				if err == nil {
					t.Fatalf("expected error for %s=%q, got nil", tc.envKey, tc.envVal)
				}
				if !strings.Contains(err.Error(), tc.envKey) {
					t.Fatalf("error %q does not mention env var %q", err.Error(), tc.envKey)
				}
			})
		}
	})
}

type nestedPtrConfig struct {
	Host string `koanf:"host"`
	Port int    `koanf:"port"`
}

type layeredConfig struct {
	FromDefault  string `koanf:"from-default"`
	FromYAML     string `koanf:"from-yaml"`
	FromEnv      string `koanf:"from-env"`
	FromOverride string `koanf:"from-override"`

	BoolFromYAML       bool          `koanf:"bool-from-yaml"`
	IntFromYAML        int           `koanf:"int-from-yaml"`
	StrFromYAML        string        `koanf:"str-from-yaml"`
	SliceFromYAML      []string      `koanf:"slice-from-yaml"`
	BoolFromEnv        bool          `koanf:"bool-from-env"`
	IntFromEnv         int           `koanf:"int-from-env"`
	StrFromEnv         string        `koanf:"str-from-env"`
	DurationFromEnv    time.Duration `koanf:"duration-from-env"`
	BoolFromOverride   bool          `koanf:"bool-from-override"`
	IntFromOverride    int           `koanf:"int-from-override"`
	StrFromOverride    string        `koanf:"str-from-override"`
	SliceFromOverride  []string      `koanf:"slice-from-override"`
	UnsetNonZeroBool   bool          `koanf:"unset-non-zero-bool"`
	UnsetNonZeroInt    int           `koanf:"unset-non-zero-int"`
	UnsetNonZeroString string        `koanf:"unset-non-zero-string"`

	PreFilledPtr *nestedPtrConfig `koanf:"prefilled-ptr"`
	NilPtr       *nestedPtrConfig `koanf:"nil-ptr"`
}

func TestLoad_LayerPrecedenceAndExplicitZeroValues(t *testing.T) {
	t.Run("enforces defaults -> yaml -> env -> overrides and explicit zero values without pointers", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "layered.yaml")
		yamlContent := `
from-yaml: yaml-value
from-env: yaml-should-be-overridden
from-override: yaml-should-be-overridden

bool-from-yaml: false
int-from-yaml: 0
str-from-yaml: ""
slice-from-yaml: []

bool-from-env: true
int-from-env: 123
str-from-env: yaml-non-empty
duration-from-env: 10s

bool-from-override: true
int-from-override: 456
str-from-override: yaml-non-empty
slice-from-override:
  - from-yaml

prefilled-ptr:
  port: 9090
`
		if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		t.Setenv("LAYER_TEST_FROM_ENV", "env-value")
		t.Setenv("LAYER_TEST_FROM_OVERRIDE", "env-should-be-overridden")
		t.Setenv("LAYER_TEST_BOOL_FROM_ENV", "false")
		t.Setenv("LAYER_TEST_INT_FROM_ENV", "0")
		t.Setenv("LAYER_TEST_STR_FROM_ENV", "")
		t.Setenv("LAYER_TEST_DURATION_FROM_ENV", "0s")
		t.Setenv("LAYER_TEST_BOOL_FROM_OVERRIDE", "true")
		t.Setenv("LAYER_TEST_INT_FROM_OVERRIDE", "789")
		t.Setenv("LAYER_TEST_STR_FROM_OVERRIDE", "env-non-empty")

		cfg := layeredConfig{
			FromDefault:  "default-value",
			FromYAML:     "default-should-be-overridden",
			FromEnv:      "default-should-be-overridden",
			FromOverride: "default-should-be-overridden",

			BoolFromYAML:      true,
			IntFromYAML:       42,
			StrFromYAML:       "non-empty-default",
			SliceFromYAML:     []string{"default-item"},
			BoolFromEnv:       true,
			IntFromEnv:        42,
			StrFromEnv:        "non-empty-default",
			DurationFromEnv:   5 * time.Second,
			BoolFromOverride:  true,
			IntFromOverride:   42,
			StrFromOverride:   "non-empty-default",
			SliceFromOverride: []string{"default-item"},

			UnsetNonZeroBool:   true,
			UnsetNonZeroInt:    99,
			UnsetNonZeroString: "keep-default",

			PreFilledPtr: &nestedPtrConfig{
				Host: "127.0.0.1",
				Port: 8080,
			},
			NilPtr: nil,
		}

		err := config.Load(
			&cfg,
			config.WithFile(yamlPath),
			config.WithEnvPrefix("layer-test"),
			config.WithOverrides(map[string]any{
				"from-override":       "override-value",
				"bool-from-override":  false,
				"int-from-override":   0,
				"str-from-override":   "",
				"slice-from-override": []string{},
			}),
		)
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}

		if cfg.FromDefault != "default-value" {
			t.Errorf("FromDefault = %q, want default-value", cfg.FromDefault)
		}
		if cfg.FromYAML != "yaml-value" {
			t.Errorf("FromYAML = %q, want yaml-value", cfg.FromYAML)
		}
		if cfg.FromEnv != "env-value" {
			t.Errorf("FromEnv = %q, want env-value", cfg.FromEnv)
		}
		if cfg.FromOverride != "override-value" {
			t.Errorf("FromOverride = %q, want override-value", cfg.FromOverride)
		}

		if cfg.BoolFromYAML {
			t.Errorf("BoolFromYAML = true, want false")
		}
		if cfg.IntFromYAML != 0 {
			t.Errorf("IntFromYAML = %d, want 0", cfg.IntFromYAML)
		}
		if cfg.StrFromYAML != "" {
			t.Errorf("StrFromYAML = %q, want empty string", cfg.StrFromYAML)
		}
		if len(cfg.SliceFromYAML) != 0 {
			t.Errorf("SliceFromYAML = %#v, want empty slice", cfg.SliceFromYAML)
		}

		if cfg.BoolFromEnv {
			t.Errorf("BoolFromEnv = true, want false")
		}
		if cfg.IntFromEnv != 0 {
			t.Errorf("IntFromEnv = %d, want 0", cfg.IntFromEnv)
		}
		if cfg.StrFromEnv != "" {
			t.Errorf("StrFromEnv = %q, want empty string", cfg.StrFromEnv)
		}
		if cfg.DurationFromEnv != 0 {
			t.Errorf("DurationFromEnv = %v, want 0s", cfg.DurationFromEnv)
		}

		if cfg.BoolFromOverride {
			t.Errorf("BoolFromOverride = true, want false")
		}
		if cfg.IntFromOverride != 0 {
			t.Errorf("IntFromOverride = %d, want 0", cfg.IntFromOverride)
		}
		if cfg.StrFromOverride != "" {
			t.Errorf("StrFromOverride = %q, want empty string", cfg.StrFromOverride)
		}
		if len(cfg.SliceFromOverride) != 0 {
			t.Errorf("SliceFromOverride = %#v, want empty slice", cfg.SliceFromOverride)
		}

		if !cfg.UnsetNonZeroBool || cfg.UnsetNonZeroInt != 99 || cfg.UnsetNonZeroString != "keep-default" {
			t.Errorf("unset defaults altered: bool=%v int=%d str=%q",
				cfg.UnsetNonZeroBool, cfg.UnsetNonZeroInt, cfg.UnsetNonZeroString)
		}

		if cfg.PreFilledPtr == nil || cfg.PreFilledPtr.Host != "127.0.0.1" || cfg.PreFilledPtr.Port != 9090 {
			t.Errorf("PreFilledPtr = %+v, want Host=127.0.0.1 Port=9090", cfg.PreFilledPtr)
		}
		if cfg.NilPtr != nil {
			t.Errorf("NilPtr = %+v, want nil", cfg.NilPtr)
		}
	})

	t.Run("multiple WithOverrides calls apply in order and support nested maps", func(t *testing.T) {
		cfg := yamlTestConfig{Service: "default"}
		cfg.HTTP.Host = "127.0.0.1"
		cfg.HTTP.BindPort = 8080

		err := config.Load(
			&cfg,
			config.WithOverrides(map[string]any{
				"http": map[string]any{
					"host":      "0.0.0.0",
					"bind-port": 9000,
				},
			}),
			config.WithOverrides(map[string]any{
				"http.bind-port": 9001,
			}),
		)
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.HTTP.Host != "0.0.0.0" || cfg.HTTP.BindPort != 9001 {
			t.Fatalf("HTTP = %+v, want host=0.0.0.0 bind-port=9001", cfg.HTTP)
		}
	})
}

func TestLoad_StrictUnknownKeys(t *testing.T) {
	t.Run("rejects unknown top-level key in YAML", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "unknown-top.yaml")
		if err := os.WriteFile(path, []byte("service: ok\nunknown-field: boom\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		var cfg yamlTestConfig
		err := config.Load(&cfg, config.WithFile(path))
		if err == nil {
			t.Fatal("expected error for unknown top-level YAML key, got nil")
		}
		if !strings.Contains(err.Error(), "unknown-field") {
			t.Fatalf("error %q does not name unknown key %q", err.Error(), "unknown-field")
		}
	})

	t.Run("rejects unknown nested key and null-valued unknown key in YAML", func(t *testing.T) {
		cases := []struct {
			name    string
			content string
			wantKey string
		}{
			{
				name:    "nested typo",
				content: "http:\n  bind-port: 8080\n  bind-portt: 9090\n",
				wantKey: "bind-portt",
			},
			{
				name:    "null-valued unknown key",
				content: "http:\n  ghost-key: null\n",
				wantKey: "ghost-key",
			},
			{
				name:    "case mismatch key",
				content: "HTTP:\n  bind-port: 8080\n",
				wantKey: "HTTP",
			},
			{
				name:    "ignored field in YAML",
				content: "Ignored: secret\n",
				wantKey: "Ignored",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, "config.yaml")
				if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
					t.Fatalf("write yaml: %v", err)
				}

				var cfg envMappingConfig
				err := config.Load(&cfg, config.WithFile(path))
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				if !strings.Contains(err.Error(), tc.wantKey) {
					t.Fatalf("error %q does not mention %q", err.Error(), tc.wantKey)
				}
			})
		}
	})

	t.Run("rejects unknown keys in explicit overrides", func(t *testing.T) {
		cases := []struct {
			name      string
			overrides map[string]any
			wantKey   string
		}{
			{
				name:      "dotted unknown key",
				overrides: map[string]any{"http.typo-port": 8080},
				wantKey:   "typo-port",
			},
			{
				name: "nested unknown key",
				overrides: map[string]any{
					"http": map[string]any{"bad-key": true},
				},
				wantKey: "bad-key",
			},
			{
				name:      "ignored field in overrides",
				overrides: map[string]any{"Ignored": "nope"},
				wantKey:   "Ignored",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var cfg envMappingConfig
				err := config.Load(&cfg, config.WithOverrides(tc.overrides))
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				if !strings.Contains(err.Error(), tc.wantKey) {
					t.Fatalf("error %q does not mention %q", err.Error(), tc.wantKey)
				}
			})
		}
	})

	t.Run("rejects unknown prefixed environment variables", func(t *testing.T) {
		cases := []struct {
			name   string
			envKey string
			envVal string
		}{
			{name: "typo in prefixed env var", envKey: "STRICT_APP_HTTP_BIND_PORTT", envVal: "8080"},
			{name: "attempt to set map field via prefixed env var", envKey: "STRICT_APP_LABELS", envVal: "a=b"},
			{name: "attempt to set map subkey via prefixed env var", envKey: "STRICT_APP_LABELS_ENV", envVal: "prod"},
			{name: "attempt to set ignored field via prefixed env var", envKey: "STRICT_APP_IGNORED", envVal: "x"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv(tc.envKey, tc.envVal)
				var cfg envMappingConfig
				err := config.Load(&cfg, config.WithEnvPrefix("strict-app"))
				if err == nil {
					t.Fatalf("expected error for unknown env var %s, got nil", tc.envKey)
				}
				if !strings.Contains(err.Error(), tc.envKey) {
					t.Fatalf("error %q does not mention unknown env var %q", err.Error(), tc.envKey)
				}
			})
		}
	})

	t.Run("allows unrelated env vars outside configured prefix and when prefix is omitted", func(t *testing.T) {
		t.Setenv("SOME_UNRELATED_VAR", "ignored")
		t.Setenv("STRICT_APP2_HTTP_BIND_PORT", "8088")

		var cfg envMappingConfig
		if err := config.Load(&cfg, config.WithEnvPrefix("strict-app2")); err != nil {
			t.Fatalf("unexpected error with unrelated env var: %v", err)
		}
		if cfg.HTTP.BindPort != 8088 {
			t.Errorf("BindPort = %d, want 8088", cfg.HTTP.BindPort)
		}

		var cfg2 envMappingConfig
		if err := config.Load(&cfg2); err != nil {
			t.Fatalf("unexpected error without prefix: %v", err)
		}
	})

	t.Run("allows dynamic keys inside map fields in YAML and overrides while rejecting unknown keys inside map struct values", func(t *testing.T) {
		type endpointCfg struct {
			URL     string `koanf:"url"`
			Retries int    `koanf:"retries"`
		}
		type serviceMapCfg struct {
			Endpoints map[string]endpointCfg `koanf:"endpoints"`
		}

		dir := t.TempDir()
		validPath := filepath.Join(dir, "valid.yaml")
		if err := os.WriteFile(validPath, []byte("endpoints:\n  billing:\n    url: https://billing.internal\n    retries: 3\n"), 0o600); err != nil {
			t.Fatalf("write valid yaml: %v", err)
		}

		var validCfg serviceMapCfg
		if err := config.Load(&validCfg, config.WithFile(validPath), config.WithOverrides(map[string]any{
			"endpoints.shipping.url":     "https://shipping.internal",
			"endpoints.shipping.retries": 5,
		})); err != nil {
			t.Fatalf("valid map struct config failed: %v", err)
		}
		if validCfg.Endpoints["billing"].Retries != 3 || validCfg.Endpoints["shipping"].Retries != 5 {
			t.Fatalf("unexpected endpoints: %+v", validCfg.Endpoints)
		}

		badPath := filepath.Join(dir, "bad.yaml")
		if err := os.WriteFile(badPath, []byte("endpoints:\n  billing:\n    url: https://billing.internal\n    retires: 3\n"), 0o600); err != nil {
			t.Fatalf("write bad yaml: %v", err)
		}
		var badCfg serviceMapCfg
		err := config.Load(&badCfg, config.WithFile(badPath))
		if err == nil {
			t.Fatal("expected error for typo inside map struct value, got nil")
		}
		if !strings.Contains(err.Error(), "retires") {
			t.Fatalf("error %q does not mention typo key %q", err.Error(), "retires")
		}
	})

	t.Run("rejects ambiguous schema with colliding env var names", func(t *testing.T) {
		type collidingConfig struct {
			BindPortDash       int `koanf:"bind-port"`
			BindPortUnderscore int `koanf:"bind_port"`
		}
		var cfg collidingConfig
		err := config.Load(&cfg, config.WithEnvPrefix("dup"))
		if err == nil {
			t.Fatal("expected error for colliding env var schema, got nil")
		}
		if !strings.Contains(err.Error(), "DUP_BIND_PORT") {
			t.Fatalf("error %q does not mention colliding env var DUP_BIND_PORT", err.Error())
		}
	})
}

func TestLoad_EdgeCases(t *testing.T) {
	t.Run("handles time.Time leaf and empty nested YAML object without losing defaults", func(t *testing.T) {
		type edgeCfg struct {
			StartAt time.Time `koanf:"start-at"`
			HTTP    struct {
				Host string `koanf:"host"`
				Port int    `koanf:"port"`
			} `koanf:"http"`
		}

		dir := t.TempDir()
		path := filepath.Join(dir, "edge.yaml")
		if err := os.WriteFile(path, []byte("http: {}\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		t.Setenv("EDGE_START_AT", "2026-12-05T16:30:00Z")

		cfg := edgeCfg{}
		cfg.HTTP.Host = "127.0.0.1"
		cfg.HTTP.Port = 8080

		if err := config.Load(&cfg, config.WithFile(path), config.WithEnvPrefix("edge")); err != nil {
			t.Fatalf("Load() error: %v", err)
		}

		wantTime := time.Date(2026, 12, 5, 16, 30, 0, 0, time.UTC)
		if !cfg.StartAt.Equal(wantTime) {
			t.Errorf("StartAt = %v, want %v", cfg.StartAt, wantTime)
		}
		if cfg.HTTP.Host != "127.0.0.1" || cfg.HTTP.Port != 8080 {
			t.Errorf("HTTP defaults lost on empty YAML object: %+v", cfg.HTTP)
		}
	})

	t.Run("rejects unknown key inside slice of structs in YAML", func(t *testing.T) {
		type route struct {
			Path string `koanf:"path"`
		}
		type sliceStructCfg struct {
			Routes []route `koanf:"routes"`
		}

		dir := t.TempDir()
		path := filepath.Join(dir, "routes.yaml")
		if err := os.WriteFile(path, []byte("routes:\n  - path: /health\n    bogus: 1\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		var cfg sliceStructCfg
		err := config.Load(&cfg, config.WithFile(path))
		if err == nil {
			t.Fatal("expected error for unknown key inside slice element struct, got nil")
		}
		if !strings.Contains(err.Error(), "bogus") {
			t.Fatalf("error %q does not mention bogus", err.Error())
		}
	})

	t.Run("supports anonymous embedded struct with explicit koanf tag across YAML, env, and overrides", func(t *testing.T) {
		type EmbeddedLog struct {
			Level  string `koanf:"level"`
			Format string `koanf:"format"`
		}
		type appCfg struct {
			EmbeddedLog `koanf:"log"`
		}

		dir := t.TempDir()
		path := filepath.Join(dir, "app.yaml")
		if err := os.WriteFile(path, []byte("log:\n  level: warn\n  format: text\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		t.Setenv("EMBED_APP_LOG_LEVEL", "debug")

		var cfg appCfg
		err := config.Load(
			&cfg,
			config.WithFile(path),
			config.WithEnvPrefix("embed-app"),
			config.WithOverrides(map[string]any{"log.format": "console"}),
		)
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.Level != "debug" || cfg.Format != "console" {
			t.Fatalf("EmbeddedLog = %+v, want level=debug format=console", cfg.EmbeddedLog)
		}
	})

	t.Run("rejects separator-only env prefix instead of silently disabling prefix validation", func(t *testing.T) {
		for _, prefix := range []string{"-", "___", ".-."} {
			var cfg yamlTestConfig
			if err := config.Load(&cfg, config.WithEnvPrefix(prefix)); err == nil {
				t.Errorf("expected error for separator-only env prefix %q, got nil", prefix)
			}
		}
	})
}
