package httpx_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yuqianzhong/quay/config"
	"github.com/yuqianzhong/quay/httpx"
)

func TestServerOptionsDefaultsAndValidation(t *testing.T) {
	t.Parallel()

	t.Run("ProductionSafeDefaults", func(t *testing.T) {
		t.Parallel()

		opts := httpx.NewServerOptions()
		if opts.Addr != ":8080" {
			t.Fatalf("Addr = %q, want %q", opts.Addr, ":8080")
		}
		if opts.ReadHeaderTimeout != 5*time.Second {
			t.Fatalf("ReadHeaderTimeout = %v, want 5s", opts.ReadHeaderTimeout)
		}
		if opts.ReadTimeout != 15*time.Second {
			t.Fatalf("ReadTimeout = %v, want 15s", opts.ReadTimeout)
		}
		if opts.WriteTimeout != 30*time.Second {
			t.Fatalf("WriteTimeout = %v, want 30s", opts.WriteTimeout)
		}
		if opts.IdleTimeout != 60*time.Second {
			t.Fatalf("IdleTimeout = %v, want 60s", opts.IdleTimeout)
		}
		if opts.ShutdownTimeout != 15*time.Second {
			t.Fatalf("ShutdownTimeout = %v, want 15s", opts.ShutdownTimeout)
		}
		if opts.MaxHeaderBytes != 1<<20 {
			t.Fatalf("MaxHeaderBytes = %d, want %d", opts.MaxHeaderBytes, 1<<20)
		}
		if len(opts.TrustedProxies) != 0 {
			t.Fatalf("TrustedProxies = %v, want empty", opts.TrustedProxies)
		}
		if opts.TrustRealIPHeader {
			t.Fatal("TrustRealIPHeader = true, want false")
		}
		if opts.IgnoreRequestID {
			t.Fatal("IgnoreRequestID = true, want false")
		}
		if opts.EnableHealthzLog {
			t.Fatal("EnableHealthzLog = true, want false")
		}
		if err := opts.Validate(); err != nil {
			t.Fatalf("default Validate() error = %v, want nil", err)
		}

		durationMarshaler := json.WithMarshalers(json.MarshalToFunc(func(enc *jsontext.Encoder, d time.Duration) error {
			return enc.WriteToken(jsontext.String(d.String()))
		}))
		raw, err := json.Marshal(opts, durationMarshaler)
		if err != nil {
			t.Fatalf("json.Marshal(opts) failed: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}
		for _, key := range []string{
			"addr",
			"read_header_timeout",
			"read_timeout",
			"write_timeout",
			"idle_timeout",
			"shutdown_timeout",
			"max_header_bytes",
			"trusted_proxies",
			"trust_real_ip_header",
			"ignore_request_id",
			"enable_healthz_log",
		} {
			if _, ok := m[key]; !ok {
				t.Errorf("JSON output missing key %q: %s", key, string(raw))
			}
		}
	})

	t.Run("ValidateRejectsInvalidFields", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name   string
			mutate func(*httpx.ServerOptions)
		}{
			{name: "EmptyAddr", mutate: func(o *httpx.ServerOptions) { o.Addr = "" }},
			{name: "MissingPort", mutate: func(o *httpx.ServerOptions) { o.Addr = "127.0.0.1" }},
			{name: "InvalidPortText", mutate: func(o *httpx.ServerOptions) { o.Addr = ":notaport" }},
			{name: "PortOutOfRange", mutate: func(o *httpx.ServerOptions) { o.Addr = ":70000" }},
			{name: "ZeroReadHeaderTimeout", mutate: func(o *httpx.ServerOptions) { o.ReadHeaderTimeout = 0 }},
			{name: "NegativeReadTimeout", mutate: func(o *httpx.ServerOptions) { o.ReadTimeout = -time.Second }},
			{name: "NegativeWriteTimeout", mutate: func(o *httpx.ServerOptions) { o.WriteTimeout = -time.Second }},
			{name: "NegativeIdleTimeout", mutate: func(o *httpx.ServerOptions) { o.IdleTimeout = -time.Second }},
			{name: "ZeroShutdownTimeout", mutate: func(o *httpx.ServerOptions) { o.ShutdownTimeout = 0 }},
			{name: "ZeroMaxHeaderBytes", mutate: func(o *httpx.ServerOptions) { o.MaxHeaderBytes = 0 }},
			{name: "BareIPTrustedProxy", mutate: func(o *httpx.ServerOptions) { o.TrustedProxies = []string{"127.0.0.1"} }},
			{name: "MalformedCIDRTrustedProxy", mutate: func(o *httpx.ServerOptions) { o.TrustedProxies = []string{"10.0.0.0/33"} }},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				opts := httpx.NewServerOptions()
				tc.mutate(opts)
				if err := opts.Validate(); err == nil {
					t.Fatalf("Validate() = nil, want error for %s", tc.name)
				}
			})
		}
	})

	t.Run("ValidateAllowsEphemeralPortZeroReadWriteIdleAndValidCIDRs", func(t *testing.T) {
		t.Parallel()

		opts := httpx.NewServerOptions()
		opts.Addr = "127.0.0.1:0"
		opts.ReadTimeout = 0
		opts.WriteTimeout = 0
		opts.IdleTimeout = 0
		opts.TrustedProxies = []string{"10.0.0.0/8", "172.16.0.1/12", "::1/128", "fd00::/8"}

		if err := opts.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want nil", err)
		}

		prefixes, err := httpx.ParseTrustedProxies(opts.TrustedProxies)
		if err != nil {
			t.Fatalf("ParseTrustedProxies() error = %v", err)
		}
		if len(prefixes) != 4 {
			t.Fatalf("len(prefixes) = %d, want 4", len(prefixes))
		}
		if prefixes[1].String() != "172.16.0.0/12" {
			t.Fatalf("prefixes[1] = %s, want masked 172.16.0.0/12", prefixes[1].String())
		}
	})
}

type appConfig struct {
	HTTP httpx.ServerOptions `json:"http" koanf:"http"`
}

func (c *appConfig) Validate() error {
	return c.HTTP.Validate()
}

func TestServerOptionsConfigLoadIntegration(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "config.yaml")
	yamlContent := `http:
  addr: "127.0.0.1:9090"
  read_header_timeout: 3s
  read_timeout: 10s
  write_timeout: 20s
  idle_timeout: 45s
  shutdown_timeout: 8s
  max_header_bytes: 524288
  trusted_proxies:
    - "10.0.0.0/8"
  trust_real_ip_header: true
  ignore_request_id: true
  enable_healthz_log: true
`
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write yaml failed: %v", err)
	}

	t.Setenv("QUAY_TEST_HTTP__SHUTDOWN_TIMEOUT", "12s")
	t.Setenv("QUAY_TEST_HTTP__TRUSTED_PROXIES", "10.0.0.0/8,192.168.0.0/16")

	cfg := appConfig{
		HTTP: *httpx.NewServerOptions(),
	}
	if err := config.Load(
		&cfg,
		config.WithFile(yamlPath),
		config.WithEnv("QUAY_TEST"),
		config.WithOverrides(map[string]any{
			"http.write_timeout": "25s",
		}),
	); err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}

	if cfg.HTTP.Addr != "127.0.0.1:9090" {
		t.Fatalf("Addr = %q, want 127.0.0.1:9090", cfg.HTTP.Addr)
	}
	if cfg.HTTP.ReadHeaderTimeout != 3*time.Second {
		t.Fatalf("ReadHeaderTimeout = %v, want 3s", cfg.HTTP.ReadHeaderTimeout)
	}
	if cfg.HTTP.WriteTimeout != 25*time.Second {
		t.Fatalf("WriteTimeout = %v, want 25s", cfg.HTTP.WriteTimeout)
	}
	if cfg.HTTP.ShutdownTimeout != 12*time.Second {
		t.Fatalf("ShutdownTimeout = %v, want 12s", cfg.HTTP.ShutdownTimeout)
	}
	if cfg.HTTP.MaxHeaderBytes != 524288 {
		t.Fatalf("MaxHeaderBytes = %d, want 524288", cfg.HTTP.MaxHeaderBytes)
	}
	if len(cfg.HTTP.TrustedProxies) != 2 || cfg.HTTP.TrustedProxies[1] != "192.168.0.0/16" {
		t.Fatalf("TrustedProxies = %v, want [10.0.0.0/8 192.168.0.0/16]", cfg.HTTP.TrustedProxies)
	}
	if !cfg.HTTP.TrustRealIPHeader || !cfg.HTTP.IgnoreRequestID || !cfg.HTTP.EnableHealthzLog {
		t.Fatalf("bool flags = (%v, %v, %v), want all true",
			cfg.HTTP.TrustRealIPHeader, cfg.HTTP.IgnoreRequestID, cfg.HTTP.EnableHealthzLog)
	}

	badCfg := appConfig{HTTP: *httpx.NewServerOptions()}
	err := config.Load(&badCfg, config.WithOverrides(map[string]any{
		"http.max_header_bytes": 0,
		"http.trusted_proxies":  []string{"not-a-cidr"},
	}))
	if err == nil {
		t.Fatal("config.Load with invalid ServerOptions = nil, want validation error")
	}
}
