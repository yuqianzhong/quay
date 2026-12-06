package config_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/yuqianzhong/quay/config"
)

type decodeAttrConfig struct {
	HTTP struct {
		Host        string        `koanf:"host"`
		BindPort    int           `koanf:"bind-port"`
		ReadTimeout time.Duration `koanf:"read-timeout"`
	} `koanf:"http"`
}

func TestLoad_StructuredDecodeErrorAttribution(t *testing.T) {
	t.Run("attributes unknown YAML key with field path and YAML source", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, []byte("http:\n  typo-port: 8080\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		var cfg decodeAttrConfig
		err := config.Load(&cfg, config.WithFile(path))
		if err == nil {
			t.Fatal("expected error, got nil")
		}

		cfgErr, ok := errors.AsType[*config.Error](err)
		if !ok {
			t.Fatalf("expected *config.Error, got %T: %v", err, err)
		}
		if cfgErr.Stage != config.StageDecode {
			t.Errorf("Stage = %q, want %q", cfgErr.Stage, config.StageDecode)
		}

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError via errors.AsType, got %v", err)
		}
		if fe.Field != "http.typo-port" {
			t.Errorf("Field = %q, want %q", fe.Field, "http.typo-port")
		}
		if fe.Source.Layer != config.LayerYAML {
			t.Errorf("Source.Layer = %q, want %q", fe.Source.Layer, config.LayerYAML)
		}
		if fe.Source.Key != "http.typo-port" {
			t.Errorf("Source.Key = %q, want %q", fe.Source.Key, "http.typo-port")
		}
		if fe.Source.File != path {
			t.Errorf("Source.File = %q, want %q", fe.Source.File, path)
		}
	})

	t.Run("attributes unknown prefixed env var with env source", func(t *testing.T) {
		t.Setenv("ATTR_APP_HTTP_UNKNOWN", "123")

		var cfg decodeAttrConfig
		err := config.Load(&cfg, config.WithEnvPrefix("attr-app"))
		if err == nil {
			t.Fatal("expected error, got nil")
		}

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
		}
		if fe.Stage != config.StageDecode {
			t.Errorf("Stage = %q, want %q", fe.Stage, config.StageDecode)
		}
		if fe.Source.Layer != config.LayerEnv {
			t.Errorf("Source.Layer = %q, want %q", fe.Source.Layer, config.LayerEnv)
		}
		if fe.Source.Key != "ATTR_APP_HTTP_UNKNOWN" {
			t.Errorf("Source.Key = %q, want %q", fe.Source.Key, "ATTR_APP_HTTP_UNKNOWN")
		}
	})

	t.Run("attributes invalid env value with field path and env var name", func(t *testing.T) {
		t.Setenv("ATTR_ENV_HTTP_BIND_PORT", "not-a-number")

		var cfg decodeAttrConfig
		err := config.Load(&cfg, config.WithEnvPrefix("attr-env"))
		if err == nil {
			t.Fatal("expected error, got nil")
		}

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
		}
		if fe.Stage != config.StageDecode {
			t.Errorf("Stage = %q, want %q", fe.Stage, config.StageDecode)
		}
		if fe.Field != "http.bind-port" {
			t.Errorf("Field = %q, want %q", fe.Field, "http.bind-port")
		}
		if fe.Source.Layer != config.LayerEnv {
			t.Errorf("Source.Layer = %q, want %q", fe.Source.Layer, config.LayerEnv)
		}
		if fe.Source.Key != "ATTR_ENV_HTTP_BIND_PORT" {
			t.Errorf("Source.Key = %q, want %q", fe.Source.Key, "ATTR_ENV_HTTP_BIND_PORT")
		}
		if !strings.Contains(err.Error(), "http.bind-port") || !strings.Contains(err.Error(), "ATTR_ENV_HTTP_BIND_PORT") {
			t.Errorf("err.Error() = %q, want field path and env var name", err.Error())
		}
	})

	t.Run("attributes YAML decode type error with field path and YAML key", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "bad-type.yaml")
		if err := os.WriteFile(path, []byte("http:\n  bind-port: not-an-int\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		var cfg decodeAttrConfig
		err := config.Load(&cfg, config.WithFile(path))
		if err == nil {
			t.Fatal("expected error, got nil")
		}

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
		}
		if fe.Stage != config.StageDecode {
			t.Errorf("Stage = %q, want %q", fe.Stage, config.StageDecode)
		}
		if fe.Field != "http.bind-port" {
			t.Errorf("Field = %q, want %q", fe.Field, "http.bind-port")
		}
		if fe.Source.Layer != config.LayerYAML {
			t.Errorf("Source.Layer = %q, want %q", fe.Source.Layer, config.LayerYAML)
		}
		if fe.Source.Key != "http.bind-port" {
			t.Errorf("Source.Key = %q, want %q", fe.Source.Key, "http.bind-port")
		}
		if fe.Source.File != path {
			t.Errorf("Source.File = %q, want %q", fe.Source.File, path)
		}
	})

	t.Run("attributes override decode error with override source even when YAML had valid value", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "valid.yaml")
		if err := os.WriteFile(path, []byte("http:\n  bind-port: 8080\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		var cfg decodeAttrConfig
		err := config.Load(
			&cfg,
			config.WithFile(path),
			config.WithOverrides(map[string]any{"http.bind-port": "bad-override"}),
		)
		if err == nil {
			t.Fatal("expected error, got nil")
		}

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
		}
		if fe.Stage != config.StageDecode {
			t.Errorf("Stage = %q, want %q", fe.Stage, config.StageDecode)
		}
		if fe.Field != "http.bind-port" {
			t.Errorf("Field = %q, want %q", fe.Field, "http.bind-port")
		}
		if fe.Source.Layer != config.LayerOverride {
			t.Errorf("Source.Layer = %q, want %q", fe.Source.Layer, config.LayerOverride)
		}
		if fe.Source.Key != "http.bind-port" {
			t.Errorf("Source.Key = %q, want %q", fe.Source.Key, "http.bind-port")
		}
	})
}

type squashedTagAuth struct {
	Issuer string `koanf:"issuer" validate:"required"`
}

type tagValidatedEndpoint struct {
	URL string `koanf:"url" validate:"required,url"`
}

type tagValidatedConfig struct {
	Service string          `koanf:"service" validate:"required"`
	Auth    squashedTagAuth `koanf:",squash"`
	HTTP    struct {
		Host     string `koanf:"host" validate:"required"`
		BindPort int    `koanf:"bind-port" validate:"gte=1,lte=65535"`
	} `koanf:"http"`
	Endpoints map[string]tagValidatedEndpoint `koanf:"endpoints" validate:"dive"`
	Routes    []tagValidatedEndpoint          `koanf:"routes" validate:"dive"`
}

func TestLoad_StructTagValidation(t *testing.T) {
	t.Run("passes when all validator tags are satisfied", func(t *testing.T) {
		cfg := tagValidatedConfig{Service: "order-api"}
		cfg.Auth.Issuer = "https://auth.example.com"
		cfg.HTTP.Host = "127.0.0.1"
		cfg.HTTP.BindPort = 8080

		if err := config.Load(&cfg); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
	})

	t.Run("reports field paths and exact winning sources across default, YAML, env, and override", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "config.yaml")
		yamlContent := `
http:
  host: ""
  bind-port: 8080
endpoints:
  billing:
    url: not-a-url
routes:
  - url: also-bad
`
		if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		t.Setenv("TAG_APP_HTTP_BIND_PORT", "70000")

		cfg := tagValidatedConfig{
			Service: "order-api",
		}
		err := config.Load(
			&cfg,
			config.WithFile(yamlPath),
			config.WithEnvPrefix("tag-app"),
			config.WithOverrides(map[string]any{
				"service": "",
			}),
		)
		if err == nil {
			t.Fatal("expected validation error, got nil")
		}

		cfgErr, ok := errors.AsType[*config.Error](err)
		if !ok {
			t.Fatalf("expected *config.Error, got %T: %v", err, err)
		}
		if cfgErr.Stage != config.StageTagValidate {
			t.Fatalf("Stage = %q, want %q", cfgErr.Stage, config.StageTagValidate)
		}

		byField := make(map[string]*config.FieldError, len(cfgErr.Errors))
		for _, fe := range cfgErr.Errors {
			byField[fe.Field] = fe
		}

		check := func(field string, wantLayer config.Layer, wantKey string, wantRule string) {
			t.Helper()
			fe, ok := byField[field]
			if !ok {
				t.Fatalf("missing FieldError for %q; got fields: %v (err: %v)", field, byField, err)
			}
			if fe.Stage != config.StageTagValidate {
				t.Errorf("%s Stage = %q, want %q", field, fe.Stage, config.StageTagValidate)
			}
			if fe.Source.Layer != wantLayer {
				t.Errorf("%s Source.Layer = %q, want %q", field, fe.Source.Layer, wantLayer)
			}
			if fe.Source.Key != wantKey {
				t.Errorf("%s Source.Key = %q, want %q", field, fe.Source.Key, wantKey)
			}
			if fe.Rule != wantRule {
				t.Errorf("%s Rule = %q, want %q", field, fe.Rule, wantRule)
			}
		}

		check("service", config.LayerOverride, "service", "required")
		check("issuer", config.LayerDefault, "issuer", "required")
		check("http.host", config.LayerYAML, "http.host", "required")
		check("http.bind-port", config.LayerEnv, "TAG_APP_HTTP_BIND_PORT", "lte=65535")
		check("endpoints.billing.url", config.LayerYAML, "endpoints.billing.url", "url")
		check("routes[0].url", config.LayerYAML, "routes", "url")
	})

	t.Run("resolves top-level and nested fields on anonymous root struct", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "anon.yaml")
		yamlContent := `
api-key: short-anon-secret
http:
  bind-port: 70000
  token: tiny-tok
`
		if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		t.Setenv("ANON_APP_HTTP_BIND_PORT", "80000")

		cfg := struct {
			Service string `koanf:"service" validate:"required"`
			APIKey  string `koanf:"api-key" sensitive:"true" validate:"min=20"`
			HTTP    struct {
				BindPort int    `koanf:"bind-port" validate:"lte=65535"`
				Token    string `koanf:"token" sensitive:"true" validate:"min=16"`
			} `koanf:"http"`
		}{}

		err := config.Load(&cfg, config.WithFile(yamlPath), config.WithEnvPrefix("anon-app"))
		if err == nil {
			t.Fatal("expected validation error, got nil")
		}
		assertNoSecretLeak(t, err, "short-anon-secret", "tiny-tok")

		cfgErr, ok := errors.AsType[*config.Error](err)
		if !ok {
			t.Fatalf("expected *config.Error, got %T: %v", err, err)
		}
		if cfgErr.Stage != config.StageTagValidate {
			t.Fatalf("Stage = %q, want %q", cfgErr.Stage, config.StageTagValidate)
		}

		byField := make(map[string]*config.FieldError, len(cfgErr.Errors))
		for _, fe := range cfgErr.Errors {
			byField[fe.Field] = fe
		}

		checkAnon := func(field string, wantLayer config.Layer, wantKey string, wantSensitive bool) {
			t.Helper()
			fe, ok := byField[field]
			if !ok {
				t.Fatalf("missing FieldError for %q; got fields: %v (err: %v)", field, byField, err)
			}
			if fe.Source.Layer != wantLayer || fe.Source.Key != wantKey {
				t.Errorf("%s Source = %+v, want layer=%q key=%q", field, fe.Source, wantLayer, wantKey)
			}
			if fe.Sensitive != wantSensitive {
				t.Errorf("%s Sensitive = %v, want %v", field, fe.Sensitive, wantSensitive)
			}
			if wantSensitive && !strings.Contains(fe.Message, config.RedactedValue) {
				t.Errorf("%s Message = %q, want %s", field, fe.Message, config.RedactedValue)
			}
		}

		checkAnon("service", config.LayerDefault, "service", false)
		checkAnon("api-key", config.LayerYAML, "api-key", true)
		checkAnon("http.bind-port", config.LayerEnv, "ANON_APP_HTTP_BIND_PORT", false)
		checkAnon("http.token", config.LayerYAML, "http.token", true)
	})
}

type orderTracker struct {
	calls []string
}

func (t *orderTracker) record(name string) {
	if t != nil {
		t.calls = append(t.calls, name)
	}
}

type dfsLeaf struct {
	tracker *orderTracker `koanf:"-"`
	Name    string        `koanf:"name"`
	FailErr error         `koanf:"-"`
}

func (l *dfsLeaf) Validate() error {
	l.tracker.record("leaf:" + l.Name)
	return l.FailErr
}

type dfsBranchA struct {
	tracker *orderTracker `koanf:"-"`
	Leaf    dfsLeaf       `koanf:"leaf"`
}

func (b *dfsBranchA) Validate() error {
	b.tracker.record("branch-a")
	return nil
}

type dfsBranchB struct {
	tracker *orderTracker `koanf:"-"`
}

func (b dfsBranchB) Validate() error {
	b.tracker.record("branch-b")
	return nil
}

type DFSEmbedded struct {
	tracker *orderTracker `koanf:"-"`
	Code    string        `koanf:"code"`
}

func (e *DFSEmbedded) Validate() error {
	e.tracker.record("embedded:" + e.Code)
	return nil
}

type dfsRootConfig struct {
	tracker     *orderTracker `koanf:"-"`
	DFSEmbedded `koanf:",squash"`
	BranchA     dfsBranchA         `koanf:"branch-a"`
	BranchB     dfsBranchB         `koanf:"branch-b"`
	Optional    *dfsLeaf           `koanf:"optional"`
	NilOptional *dfsLeaf           `koanf:"nil-optional"`
	Items       []dfsLeaf          `koanf:"items"`
	Targets     map[string]dfsLeaf `koanf:"targets"`
	Ignored     dfsLeaf            `koanf:"-"`
	Port        int                `koanf:"port" validate:"gte=1"`
}

func (r *dfsRootConfig) Validate() error {
	r.tracker.record("root")
	return nil
}

type PromotedEmbedded struct {
	calls *int   `koanf:"-"`
	Value string `koanf:"value"`
}

func (e *PromotedEmbedded) Validate() error {
	if e.calls != nil {
		*e.calls++
	}
	return nil
}

type promotedExportedWrapper struct {
	PromotedEmbedded `koanf:",squash"`
	Other            string `koanf:"other"`
}

type promotedUnexportedEmbedded struct {
	calls *int   `koanf:"-"`
	Value string `koanf:"value"`
}

func (e *promotedUnexportedEmbedded) Validate() error {
	if e.calls != nil {
		*e.calls++
	}
	return nil
}

type promotedUnexportedWrapper struct {
	promotedUnexportedEmbedded `koanf:",squash"`
	Other                      string `koanf:"other"`
}

func TestLoad_ValidationPipelineOrderAndRecursiveValidate(t *testing.T) {
	t.Run("enforces strict order: decode -> tag validation -> custom Validate", func(t *testing.T) {
		t.Run("decode failure skips tag validation and custom Validate", func(t *testing.T) {
			tracker := &orderTracker{}
			cfg := dfsRootConfig{
				tracker: tracker,
				Port:    0,
			}
			err := config.Load(&cfg, config.WithOverrides(map[string]any{
				"port": "not-an-int",
			}))
			if err == nil {
				t.Fatal("expected decode error, got nil")
			}
			if cfgErr, ok := errors.AsType[*config.Error](err); !ok || cfgErr.Stage != config.StageDecode {
				t.Fatalf("expected StageDecode error, got %v", err)
			}
			if len(tracker.calls) != 0 {
				t.Errorf("custom Validate should not run on decode failure, calls = %v", tracker.calls)
			}
		})

		t.Run("tag validation failure skips custom Validate", func(t *testing.T) {
			tracker := &orderTracker{}
			cfg := dfsRootConfig{
				tracker: tracker,
				Port:    0,
			}
			err := config.Load(&cfg)
			if err == nil {
				t.Fatal("expected tag validation error, got nil")
			}
			if cfgErr, ok := errors.AsType[*config.Error](err); !ok || cfgErr.Stage != config.StageTagValidate {
				t.Fatalf("expected StageTagValidate error, got %v", err)
			}
			if len(tracker.calls) != 0 {
				t.Errorf("custom Validate should not run on tag validation failure, calls = %v", tracker.calls)
			}
		})
	})

	t.Run("executes Validate depth-first across root, embedded, nested, pointers, slices, and maps", func(t *testing.T) {
		tracker := &orderTracker{}
		cfg := dfsRootConfig{
			tracker:     tracker,
			DFSEmbedded: DFSEmbedded{tracker: tracker, Code: "emb"},
			BranchA: dfsBranchA{
				tracker: tracker,
				Leaf:    dfsLeaf{tracker: tracker, Name: "a-leaf"},
			},
			BranchB:     dfsBranchB{tracker: tracker},
			Optional:    &dfsLeaf{tracker: tracker, Name: "opt"},
			NilOptional: nil,
			Items: []dfsLeaf{
				{tracker: tracker, Name: "item-0"},
				{tracker: tracker, Name: "item-1"},
			},
			Targets: map[string]dfsLeaf{
				"beta":  {tracker: tracker, Name: "map-beta"},
				"alpha": {tracker: tracker, Name: "map-alpha"},
			},
			Ignored: dfsLeaf{tracker: tracker, Name: "ignored"},
			Port:    8080,
		}

		if err := config.Load(&cfg); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}

		want := []string{
			"root",
			"embedded:emb",
			"branch-a",
			"leaf:a-leaf",
			"branch-b",
			"leaf:opt",
			"leaf:item-0",
			"leaf:item-1",
			"leaf:map-alpha",
			"leaf:map-beta",
		}
		if len(tracker.calls) != len(want) {
			t.Fatalf("Validate call order = %v, want %v", tracker.calls, want)
		}
		for i := range want {
			if tracker.calls[i] != want[i] {
				t.Errorf("call[%d] = %q, want %q (full: %v)", i, tracker.calls[i], want[i], tracker.calls)
			}
		}
	})

	t.Run("does not double-invoke promoted Validate on anonymous embedded struct", func(t *testing.T) {
		exportedCalls := 0
		cfg1 := promotedExportedWrapper{
			calls: &exportedCalls, Value: "ok",
			Other: "hello",
		}
		if err := config.Load(&cfg1); err != nil {
			t.Fatalf("Load() exported wrapper unexpected error: %v", err)
		}
		if exportedCalls != 1 {
			t.Fatalf("exported embedded Validate called %d times, want 1", exportedCalls)
		}

		unexportedCalls := 0
		cfg2 := promotedUnexportedWrapper{
			calls: &unexportedCalls, Value: "ok",
			Other: "hello",
		}
		if err := config.Load(&cfg2); err != nil {
			t.Fatalf("Load() unexported wrapper unexpected error: %v", err)
		}
		if unexportedCalls != 1 {
			t.Fatalf("unexported embedded Validate called %d times, want 1", unexportedCalls)
		}
	})

	t.Run("attributes custom Validate error with field path, source, and preserves sentinel error", func(t *testing.T) {
		sentinel := errors.New("db port must be even")
		t.Setenv("CUSTOM_VAL_BRANCH_A_LEAF_NAME", "primary")

		cfg := dfsRootConfig{
			Port: 8080,
			BranchA: dfsBranchA{
				Leaf: dfsLeaf{
					FailErr: sentinel,
				},
			},
		}

		err := config.Load(&cfg, config.WithEnvPrefix("custom-val"))
		if err == nil {
			t.Fatal("expected custom validation error, got nil")
		}
		cfgErr, ok := errors.AsType[*config.Error](err)
		if !ok {
			t.Fatalf("expected *config.Error, got %T: %v", err, err)
		}
		if cfgErr.Stage != config.StageCustomValidate {
			t.Errorf("Stage = %q, want %q", cfgErr.Stage, config.StageCustomValidate)
		}
		if !errors.Is(err, sentinel) {
			t.Errorf("errors.Is(err, sentinel) = false, want true")
		}

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %v", err)
		}
		if fe.Field != "branch-a.leaf" {
			t.Errorf("Field = %q, want %q", fe.Field, "branch-a.leaf")
		}
		if fe.Source.Layer != config.LayerEnv || fe.Source.Key != "CUSTOM_VAL_BRANCH_A_LEAF_NAME" {
			t.Errorf("Source = %+v, want env CUSTOM_VAL_BRANCH_A_LEAF_NAME", fe.Source)
		}
	})

	t.Run("attributes struct Validate error to higher-precedence env override over YAML container", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "http.yaml")
		if err := os.WriteFile(yamlPath, []byte("http:\n  host: 127.0.0.1\n  bind-port: 8080\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		t.Setenv("SUBTREE_APP_HTTP_BIND_PORT", "70000")

		var cfg subtreeValidateConfig
		err := config.Load(&cfg, config.WithFile(yamlPath), config.WithEnvPrefix("subtree-app"))
		if err == nil {
			t.Fatal("expected custom validation error, got nil")
		}

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
		}
		if fe.Stage != config.StageCustomValidate {
			t.Errorf("Stage = %q, want %q", fe.Stage, config.StageCustomValidate)
		}
		if fe.Field != "http" {
			t.Errorf("Field = %q, want %q", fe.Field, "http")
		}
		if fe.Source.Layer != config.LayerEnv || fe.Source.Key != "SUBTREE_APP_HTTP_BIND_PORT" {
			t.Errorf("Source = %+v, want LayerEnv / SUBTREE_APP_HTTP_BIND_PORT", fe.Source)
		}
	})
}

type subtreeHTTPConfig struct {
	Host     string `koanf:"host"`
	BindPort int    `koanf:"bind-port"`
}

func (c *subtreeHTTPConfig) Validate() error {
	if c.BindPort > 65535 {
		return fmt.Errorf("bind-port %d exceeds maximum port", c.BindPort)
	}
	return nil
}

type subtreeValidateConfig struct {
	HTTP subtreeHTTPConfig `koanf:"http"`
}

var errWeakSecret = errors.New("weak secret")

type sensitiveCreds struct {
	Username string `koanf:"username"`
	Pin      int    `koanf:"pin"`
}

type sensitiveEndpoint struct {
	URL   string `koanf:"url"`
	Token string `koanf:"token" sensitive:"true" validate:"omitempty,min=16"`
	Pin   int    `koanf:"pin" sensitive:"true"`
}

type sensitiveConfig struct {
	APIKey      string                       `koanf:"api-key" sensitive:"true" validate:"omitempty,min=20"`
	SecretPort  int                          `koanf:"secret-port" sensitive:"true"`
	SecretTTL   time.Duration                `koanf:"secret-ttl" sensitive:"true"`
	SecretCIDR  netip.Prefix                 `koanf:"secret-cidr" sensitive:"true"`
	Credentials sensitiveCreds               `koanf:"credentials" sensitive:"true"`
	Endpoints   map[string]sensitiveEndpoint `koanf:"endpoints" validate:"dive"`
	Backends    []sensitiveEndpoint          `koanf:"backends" validate:"dive"`
	CustomCheck func(*sensitiveConfig) error `koanf:"-"`
}

func (c *sensitiveConfig) Validate() error {
	if c.CustomCheck != nil {
		return c.CustomCheck(c)
	}
	return nil
}

func assertNoSecretLeak(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected non-nil error")
	}
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		msg := e.Error()
		for _, secret := range secrets {
			if strings.Contains(msg, secret) {
				t.Errorf("secret %q leaked in error chain text: %q", secret, msg)
			}
		}
		if multi, ok := e.(interface{ Unwrap() []error }); ok {
			for _, sub := range multi.Unwrap() {
				walk(sub)
			}
		}
		if single := errors.Unwrap(e); single != nil {
			walk(single)
		}
	}
	walk(err)
	if !strings.Contains(err.Error(), config.RedactedValue) {
		t.Errorf("error %q does not contain %s", err.Error(), config.RedactedValue)
	}
}

func TestLoad_SensitiveFieldErrorRedaction(t *testing.T) {
	t.Run("redacts sensitive env decode errors across types", func(t *testing.T) {
		cases := []struct {
			name   string
			envKey string
			secret string
			field  string
		}{
			{
				name:   "sensitive int from env",
				envKey: "SEC_ENV_SECRET_PORT",
				secret: "s3cr3t-port-val",
				field:  "secret-port",
			},
			{
				name:   "sensitive duration from env",
				envKey: "SEC_ENV_SECRET_TTL",
				secret: "s3cr3t-ttl-val",
				field:  "secret-ttl",
			},
			{
				name:   "sensitive TextUnmarshaler from env",
				envKey: "SEC_ENV_SECRET_CIDR",
				secret: "s3cr3t-cidr-val",
				field:  "secret-cidr",
			},
			{
				name:   "inherited sensitive struct child from env",
				envKey: "SEC_ENV_CREDENTIALS_PIN",
				secret: "s3cr3t-pin-val",
				field:  "credentials.pin",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv(tc.envKey, tc.secret)
				var cfg sensitiveConfig
				err := config.Load(&cfg, config.WithEnvPrefix("sec-env"))
				assertNoSecretLeak(t, err, tc.secret)

				fe, ok := errors.AsType[*config.FieldError](err)
				if !ok {
					t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
				}
				if !fe.Sensitive {
					t.Errorf("FieldError.Sensitive = false, want true")
				}
				if fe.Field != tc.field {
					t.Errorf("Field = %q, want %q", fe.Field, tc.field)
				}
				if fe.Source.Layer != config.LayerEnv || fe.Source.Key != tc.envKey {
					t.Errorf("Source = %+v, want env %s", fe.Source, tc.envKey)
				}
			})
		}
	})

	t.Run("redacts sensitive YAML and override decode errors including nested maps and slices", func(t *testing.T) {
		cases := []struct {
			name      string
			yaml      string
			overrides map[string]any
			secret    string
			field     string
			layer     config.Layer
		}{
			{
				name:   "YAML type mismatch on sensitive int",
				yaml:   "secret-port: yaml-secret-port\n",
				secret: "yaml-secret-port",
				field:  "secret-port",
				layer:  config.LayerYAML,
			},
			{
				name:   "YAML invalid duration on sensitive duration",
				yaml:   "secret-ttl: yaml-secret-duration\n",
				secret: "yaml-secret-duration",
				field:  "secret-ttl",
				layer:  config.LayerYAML,
			},
			{
				name:   "YAML invalid TextUnmarshaler on sensitive cidr",
				yaml:   "secret-cidr: yaml-secret-cidr\n",
				secret: "yaml-secret-cidr",
				field:  "secret-cidr",
				layer:  config.LayerYAML,
			},
			{
				name:   "YAML type mismatch on sensitive field inside map struct",
				yaml:   "endpoints:\n  billing:\n    pin: map-secret-pin\n",
				secret: "map-secret-pin",
				field:  "endpoints.billing.pin",
				layer:  config.LayerYAML,
			},
			{
				name:   "YAML type mismatch on sensitive field inside slice struct",
				yaml:   "backends:\n  - pin: slice-secret-pin\n",
				secret: "slice-secret-pin",
				field:  "backends[0].pin",
				layer:  config.LayerYAML,
			},
			{
				name:      "override type mismatch on sensitive string",
				overrides: map[string]any{"api-key": []string{"override-secret-token"}},
				secret:    "override-secret-token",
				field:     "api-key",
				layer:     config.LayerOverride,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var opts []config.Option
				if tc.yaml != "" {
					path := filepath.Join(t.TempDir(), "secret.yaml")
					if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
						t.Fatalf("write yaml: %v", err)
					}
					opts = append(opts, config.WithFile(path))
				}
				if tc.overrides != nil {
					opts = append(opts, config.WithOverrides(tc.overrides))
				}

				var cfg sensitiveConfig
				err := config.Load(&cfg, opts...)
				assertNoSecretLeak(t, err, tc.secret)

				fe, ok := errors.AsType[*config.FieldError](err)
				if !ok {
					t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
				}
				if !fe.Sensitive {
					t.Errorf("FieldError.Sensitive = false, want true")
				}
				if fe.Field != tc.field {
					t.Errorf("Field = %q, want %q", fe.Field, tc.field)
				}
				if fe.Source.Layer != tc.layer {
					t.Errorf("Source.Layer = %q, want %q", fe.Source.Layer, tc.layer)
				}
			})
		}
	})

	t.Run("redacts sensitive tag validation errors without leaking value", func(t *testing.T) {
		secret := "too-short-secret"
		t.Setenv("TAG_SEC_API_KEY", secret)

		var cfg sensitiveConfig
		err := config.Load(&cfg, config.WithEnvPrefix("tag-sec"))
		assertNoSecretLeak(t, err, secret)

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
		}
		if fe.Stage != config.StageTagValidate {
			t.Errorf("Stage = %q, want %q", fe.Stage, config.StageTagValidate)
		}
		if !fe.Sensitive {
			t.Errorf("Sensitive = false, want true")
		}
		if fe.Field != "api-key" || fe.Source.Key != "TAG_SEC_API_KEY" {
			t.Errorf("Field=%q Source=%+v, want api-key / TAG_SEC_API_KEY", fe.Field, fe.Source)
		}
	})

	t.Run("scrubs sensitive plaintext from custom Validate error while preserving safe sentinel", func(t *testing.T) {
		apiSecret := "sk-live-super-secret-key-999999"
		mapSecret := "tok-billing-secret-value-888888"
		credUser := "admin-secret-user"

		cfg := sensitiveConfig{
			APIKey: apiSecret,
			Credentials: sensitiveCreds{
				Username: credUser,
				Pin:      424242,
			},
			Endpoints: map[string]sensitiveEndpoint{
				"billing": {
					URL:   "https://billing.internal",
					Token: mapSecret,
				},
			},
			CustomCheck: func(c *sensitiveConfig) error {
				return fmt.Errorf("%w: api=%s billing=%s user=%s", errWeakSecret, c.APIKey, c.Endpoints["billing"].Token, c.Credentials.Username)
			},
		}

		err := config.Load(&cfg)
		assertNoSecretLeak(t, err, apiSecret, mapSecret, credUser)

		if !errors.Is(err, errWeakSecret) {
			t.Errorf("errors.Is(err, errWeakSecret) = false, want true")
		}
		if cfgErr, ok := errors.AsType[*config.Error](err); !ok || cfgErr.Stage != config.StageCustomValidate {
			t.Errorf("expected StageCustomValidate *config.Error, got %v", err)
		}
	})

	t.Run("retains raw input secrets for unexported TextUnmarshaler and canonicalized Duration in custom Validate", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "raw-secrets.yaml")
		rawOpaque := "opaque-raw-token-987654"
		yamlContent := fmt.Sprintf("opaque-secret: %s\nsecret-ttl: 90s\n", rawOpaque)
		if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		t.Setenv("RAW_SEC_ENV_TTL", "150s")

		cfg := rawSecretMergeConfig{
			CustomCheck: func(c *rawSecretMergeConfig) error {
				return fmt.Errorf("invalid opaque=%s rawTTL=90s canonTTL=%s rawEnvTTL=150s canonEnvTTL=%s",
					c.OpaqueSecret.raw, c.SecretTTL.String(), c.EnvTTL.String())
			},
		}

		err := config.Load(&cfg, config.WithFile(yamlPath), config.WithEnvPrefix("raw-sec"))
		assertNoSecretLeak(t, err, rawOpaque, "90s", "1m30s", "150s", "2m30s")

		if cfgErr, ok := errors.AsType[*config.Error](err); !ok || cfgErr.Stage != config.StageCustomValidate {
			t.Errorf("expected StageCustomValidate *config.Error, got %v", err)
		}
	})
}

type opaqueSecretText struct {
	raw string
}

func (o *opaqueSecretText) UnmarshalText(b []byte) error {
	o.raw = string(b)
	return nil
}

type rawSecretMergeConfig struct {
	OpaqueSecret opaqueSecretText                  `koanf:"opaque-secret" sensitive:"true"`
	SecretTTL    time.Duration                     `koanf:"secret-ttl" sensitive:"true"`
	EnvTTL       time.Duration                     `koanf:"env-ttl" sensitive:"true"`
	CustomCheck  func(*rawSecretMergeConfig) error `koanf:"-"`
}

func (c *rawSecretMergeConfig) Validate() error {
	if c.CustomCheck != nil {
		return c.CustomCheck(c)
	}
	return nil
}

type snapshotEmbedded struct {
	Environment string `koanf:"environment"`
	EmbedSecret string `koanf:"embed-secret" sensitive:"true"`
}

type snapshotSquashed struct {
	TLSEnabled bool   `koanf:"tls-enabled"`
	TLSKey     string `koanf:"tls-key" sensitive:"true"`
}

type snapshotOptional struct {
	Enabled bool `koanf:"enabled"`
}

type snapshotConfig struct {
	snapshotEmbedded `koanf:",squash"`
	TLS              snapshotSquashed `koanf:",squash"`
	Service          string           `koanf:"service"`
	HTTP             struct {
		Host         string        `koanf:"host"`
		BindPort     int           `koanf:"bind-port"`
		ReadTimeout  time.Duration `koanf:"read-timeout"`
		TrustedProxy netip.Prefix  `koanf:"trusted-proxy"`
	} `koanf:"http"`
	StartAt      time.Time                    `koanf:"start-at"`
	APIKey       string                       `koanf:"api-key" sensitive:"true"`
	EmptySecret  string                       `koanf:"empty-secret" sensitive:"true"`
	SecretPort   int                          `koanf:"secret-port" sensitive:"true"`
	Credentials  sensitiveCreds               `koanf:"credentials" sensitive:"true"`
	Endpoints    map[string]sensitiveEndpoint `koanf:"endpoints"`
	Backends     []sensitiveEndpoint          `koanf:"backends"`
	Optional     *snapshotOptional            `koanf:"optional"`
	NilOptional  *snapshotOptional            `koanf:"nil-optional"`
	IgnoredField string                       `koanf:"-"`
	unexported   string
}

func TestNewSnapshot_RedactedExport(t *testing.T) {
	t.Run("rejects invalid inputs", func(t *testing.T) {
		var nilPtr *snapshotConfig
		n := 123
		for _, tc := range []struct {
			name string
			in   any
		}{
			{name: "nil", in: nil},
			{name: "typed nil pointer", in: nilPtr},
			{name: "non-struct", in: n},
			{name: "pointer to non-struct", in: &n},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := config.NewSnapshot(tc.in); err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
			})
		}
	})

	t.Run("redacts all sensitive fields across Map, JSON, String, and slog handlers", func(t *testing.T) {
		secrets := []string{
			"embed-super-secret",
			"tls-private-key-pem",
			"sk-live-primary-api-key",
			"cred-secret-user",
			"billing-endpoint-token",
			"backend-zero-token",
			"ignored-internal-value",
			"999123",
			"777888",
		}

		cfg := snapshotConfig{
			Environment: "production",
			EmbedSecret: "embed-super-secret",
			TLS: snapshotSquashed{
				TLSEnabled: true,
				TLSKey:     "tls-private-key-pem",
			},
			Service:    "order-api",
			StartAt:    time.Date(2026, 12, 5, 16, 30, 0, 0, time.UTC),
			APIKey:     "sk-live-primary-api-key",
			SecretPort: 999123,
			Credentials: sensitiveCreds{
				Username: "cred-secret-user",
				Pin:      777888,
			},
			Endpoints: map[string]sensitiveEndpoint{
				"billing": {
					URL:   "https://billing.internal",
					Token: "billing-endpoint-token",
					Pin:   111222,
				},
			},
			Backends: []sensitiveEndpoint{
				{
					URL:   "https://backend-0.internal",
					Token: "backend-zero-token",
					Pin:   333444,
				},
			},
			Optional:     &snapshotOptional{Enabled: true},
			NilOptional:  nil,
			IgnoredField: "ignored-internal-value",
			unexported:   "private-unexported",
		}
		cfg.HTTP.Host = "0.0.0.0"
		cfg.HTTP.BindPort = 8080
		cfg.HTTP.ReadTimeout = 15 * time.Second
		cfg.HTTP.TrustedProxy = netip.MustParsePrefix("10.0.0.0/8")

		snap, err := config.NewSnapshot(&cfg)
		if err != nil {
			t.Fatalf("NewSnapshot(&cfg) error: %v", err)
		}

		snapFromVal, err := config.NewSnapshot(cfg)
		if err != nil {
			t.Fatalf("NewSnapshot(cfg) error: %v", err)
		}
		if snap.String() != snapFromVal.String() {
			t.Errorf("pointer and value snapshots differ:\nptr: %s\nval: %s", snap.String(), snapFromVal.String())
		}

		m := snap.Map()
		if m["environment"] != "production" {
			t.Errorf("environment = %v, want production", m["environment"])
		}
		if m["embed-secret"] != config.RedactedValue {
			t.Errorf("embed-secret = %v, want %s", m["embed-secret"], config.RedactedValue)
		}
		if m["tls-enabled"] != true {
			t.Errorf("tls-enabled = %v, want true", m["tls-enabled"])
		}
		if m["tls-key"] != config.RedactedValue {
			t.Errorf("tls-key = %v, want %s", m["tls-key"], config.RedactedValue)
		}
		if m["api-key"] != config.RedactedValue {
			t.Errorf("api-key = %v, want %s", m["api-key"], config.RedactedValue)
		}
		if m["empty-secret"] != config.RedactedValue {
			t.Errorf("empty-secret = %v, want %s", m["empty-secret"], config.RedactedValue)
		}
		if m["secret-port"] != config.RedactedValue {
			t.Errorf("secret-port = %v, want %s", m["secret-port"], config.RedactedValue)
		}
		if m["credentials"] != config.RedactedValue {
			t.Errorf("credentials = %v, want %s", m["credentials"], config.RedactedValue)
		}
		if _, exists := m["IgnoredField"]; exists {
			t.Errorf("koanf:\"-\" field should be excluded from snapshot")
		}
		if _, exists := m["unexported"]; exists {
			t.Errorf("unexported field should be excluded from snapshot")
		}

		httpMap, ok := m["http"].(map[string]any)
		if !ok {
			t.Fatalf("http = %T, want map[string]any", m["http"])
		}
		if httpMap["bind-port"] != 8080 || httpMap["read-timeout"] != "15s" || httpMap["trusted-proxy"] != "10.0.0.0/8" {
			t.Errorf("httpMap = %#v, want bind-port=8080 read-timeout=15s trusted-proxy=10.0.0.0/8", httpMap)
		}

		jsonBytes, err := json.Marshal(snap)
		if err != nil {
			t.Fatalf("json.Marshal(snap) error: %v", err)
		}
		jsonStr := string(jsonBytes)

		var slogJSONBuf bytes.Buffer
		slog.New(slog.NewJSONHandler(&slogJSONBuf, nil)).Info("config loaded", slog.Any("config", snap))
		slogJSONStr := slogJSONBuf.String()

		var slogTextBuf bytes.Buffer
		slog.New(slog.NewTextHandler(&slogTextBuf, nil)).Info("config loaded", slog.Any("config", snap))
		slogTextStr := slogTextBuf.String()

		for _, out := range []struct {
			name string
			body string
		}{
			{name: "JSON", body: jsonStr},
			{name: "String", body: snap.String()},
			{name: "slog JSON", body: slogJSONStr},
			{name: "slog Text", body: slogTextStr},
		} {
			for _, secret := range secrets {
				if strings.Contains(out.body, secret) {
					t.Errorf("%s leaked secret %q: %s", out.name, secret, out.body)
				}
			}
			if !strings.Contains(out.body, config.RedactedValue) {
				t.Errorf("%s missing %s: %s", out.name, config.RedactedValue, out.body)
			}
		}

		var decoded map[string]any
		if err := json.Unmarshal([]byte(slogJSONStr), &decoded); err != nil {
			t.Fatalf("slog JSON output not valid JSON: %v (%s)", err, slogJSONStr)
		}
		cfgObj, ok := decoded["config"].(map[string]any)
		if !ok {
			t.Fatalf("slog config attr = %T, want JSON object", decoded["config"])
		}
		if cfgObj["api-key"] != config.RedactedValue {
			t.Errorf("slog config.api-key = %v, want %s", cfgObj["api-key"], config.RedactedValue)
		}

		m["service"] = "mutated"
		httpMap["bind-port"] = 1
		fresh := snap.Map()
		if fresh["service"] != "order-api" {
			t.Errorf("Map() mutation leaked into snapshot: service = %v", fresh["service"])
		}
		if fresh["http"].(map[string]any)["bind-port"] != 8080 {
			t.Errorf("nested Map() mutation leaked into snapshot: bind-port = %v", fresh["http"].(map[string]any)["bind-port"])
		}
	})

	t.Run("nil Snapshot methods are nil-safe", func(t *testing.T) {
		var nilSnap *config.Snapshot
		if nilSnap.Map() != nil {
			t.Errorf("nil Map() = %v, want nil", nilSnap.Map())
		}
		if nilSnap.String() != "{}" {
			t.Errorf("nil String() = %q, want {}", nilSnap.String())
		}
		b, err := nilSnap.MarshalJSON()
		if err != nil || string(b) != "null" {
			t.Errorf("nil MarshalJSON() = %q, %v; want null, nil", string(b), err)
		}
		_ = nilSnap.LogValue()
	})
}

type ptrTextValue struct {
	raw string
}

func (p *ptrTextValue) MarshalText() ([]byte, error) {
	return []byte(p.raw), nil
}

type defaultSensitivePtrTextMapConfig struct {
	Tokens map[string]ptrTextValue `koanf:"tokens" sensitive:"true"`
}

func (c defaultSensitivePtrTextMapConfig) Validate() error {
	if tok, ok := c.Tokens["primary"]; ok {
		return fmt.Errorf("invalid token %s", tok.raw)
	}
	return nil
}

func TestPointerReceiverTextMarshalerNonAddressableValues(t *testing.T) {
	t.Run("NewSnapshot handles value struct and map elements with pointer TextMarshaler", func(t *testing.T) {
		type snapshotPtrTextConfig struct {
			Direct ptrTextValue            `koanf:"direct"`
			Items  map[string]ptrTextValue `koanf:"items"`
		}

		cfg := snapshotPtrTextConfig{
			Direct: ptrTextValue{raw: "direct-text"},
			Items: map[string]ptrTextValue{
				"first": {raw: "mapped-text"},
			},
		}

		ptrSnap, err := config.NewSnapshot(&cfg)
		if err != nil {
			t.Fatalf("NewSnapshot(&cfg) error: %v", err)
		}
		valSnap, err := config.NewSnapshot(cfg)
		if err != nil {
			t.Fatalf("NewSnapshot(cfg) error: %v", err)
		}
		if ptrSnap.String() != valSnap.String() {
			t.Errorf("pointer and value snapshots differ:\nptr: %s\nval: %s", ptrSnap.String(), valSnap.String())
		}

		m := valSnap.Map()
		if m["direct"] != "direct-text" {
			t.Errorf("direct = %#v, want %q", m["direct"], "direct-text")
		}
		items, ok := m["items"].(map[string]any)
		if !ok || items["first"] != "mapped-text" {
			t.Errorf("items = %#v, want map with first=%q", m["items"], "mapped-text")
		}
	})

	t.Run("default-layer sensitive map with pointer TextMarshaler is redacted in Validate error", func(t *testing.T) {
		const secret = "ptr-text-secret-value-999"
		cfg := defaultSensitivePtrTextMapConfig{
			Tokens: map[string]ptrTextValue{
				"primary": {raw: secret},
			},
		}

		err := config.Load(&cfg)
		if err == nil {
			t.Fatal("expected validation error, got nil")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("validation error leaked sensitive pointer TextMarshaler value: %v", err)
		}
		if !strings.Contains(err.Error(), config.RedactedValue) {
			t.Fatalf("validation error missing %s: %v", config.RedactedValue, err)
		}
	})
}

func TestNewSnapshot_RedactsStructsInsideInterfaces(t *testing.T) {
	type ifaceSecret struct {
		Host  string `koanf:"host"`
		Token string `koanf:"token" sensitive:"true"`
	}
	type ifaceConfig struct {
		Direct any            `koanf:"direct"`
		Ptr    any            `koanf:"ptr"`
		NilVal any            `koanf:"nil-val"`
		Typed  any            `koanf:"typed-nil"`
		Meta   map[string]any `koanf:"meta"`
		Items  []any          `koanf:"items"`
	}

	const (
		directSecret = "iface-direct-secret-001"
		ptrSecret    = "iface-ptr-secret-002"
		mapSecret    = "iface-map-secret-003"
		sliceSecret  = "iface-slice-secret-004"
	)

	cfg := ifaceConfig{
		Direct: ifaceSecret{Host: "db-1", Token: directSecret},
		Ptr:    &ifaceSecret{Host: "db-2", Token: ptrSecret},
		NilVal: nil,
		Typed:  (*ifaceSecret)(nil),
		Meta: map[string]any{
			"nested": ifaceSecret{Host: "db-3", Token: mapSecret},
		},
		Items: []any{
			&ifaceSecret{Host: "db-4", Token: sliceSecret},
		},
	}

	snap, err := config.NewSnapshot(&cfg)
	if err != nil {
		t.Fatalf("NewSnapshot error: %v", err)
	}

	jsonBytes, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("MarshalJSON error: %v", err)
	}
	jsonStr := string(jsonBytes)

	var slogBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&slogBuf, nil)).Info("snapshot", slog.Any("config", snap))
	slogStr := slogBuf.String()

	for _, secret := range []string{directSecret, ptrSecret, mapSecret, sliceSecret} {
		if strings.Contains(jsonStr, secret) {
			t.Fatalf("JSON snapshot leaked secret %q: %s", secret, jsonStr)
		}
		if strings.Contains(slogStr, secret) {
			t.Fatalf("slog snapshot leaked secret %q: %s", secret, slogStr)
		}
	}

	m := snap.Map()
	if direct, ok := m["direct"].(map[string]any); !ok || direct["token"] != config.RedactedValue || direct["host"] != "db-1" {
		t.Errorf("direct = %#v, want redacted token and host db-1", m["direct"])
	}
	if ptrMap, ok := m["ptr"].(map[string]any); !ok || ptrMap["token"] != config.RedactedValue || ptrMap["host"] != "db-2" {
		t.Errorf("ptr = %#v, want redacted token and host db-2", m["ptr"])
	}
	if m["nil-val"] != nil {
		t.Errorf("nil-val = %#v, want nil", m["nil-val"])
	}
	if m["typed-nil"] != nil {
		t.Errorf("typed-nil = %#v, want nil", m["typed-nil"])
	}
	meta, ok := m["meta"].(map[string]any)
	if !ok {
		t.Fatalf("meta = %#v, want map[string]any", m["meta"])
	}
	if nested, ok := meta["nested"].(map[string]any); !ok || nested["token"] != config.RedactedValue {
		t.Errorf("meta.nested = %#v, want redacted token", meta["nested"])
	}
	items, ok := m["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("items = %#v, want 1-element slice", m["items"])
	}
	if item, ok := items[0].(map[string]any); !ok || item["token"] != config.RedactedValue {
		t.Errorf("items[0] = %#v, want redacted token", items[0])
	}
}

func TestLoad_ScrubErrorHandlesUncomparableErrorsWithoutPanic(t *testing.T) {
	type innerTarget struct {
		Name string `validate:"required"`
	}
	v := validator.New()
	rawValErr := v.Struct(innerTarget{})
	if rawValErr == nil {
		t.Fatal("expected non-nil validator.ValidationErrors")
	}

	const secret = "uncomparable-secret-token-777"

	t.Run("errors.Join with validator.ValidationErrors and no secret in error", func(t *testing.T) {
		cfg := sensitiveConfig{
			APIKey: secret,
			CustomCheck: func(*sensitiveConfig) error {
				return errors.Join(rawValErr, errors.New("secondary check failed"))
			},
		}

		err := config.Load(&cfg)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if _, ok := errors.AsType[validator.ValidationErrors](err); !ok {
			t.Fatalf("expected validator.ValidationErrors preserved in error chain, got: %v", err)
		}
	})

	t.Run("errors.Join with validator.ValidationErrors and secret in sibling error", func(t *testing.T) {
		cfg := sensitiveConfig{
			APIKey: secret,
			CustomCheck: func(c *sensitiveConfig) error {
				return errors.Join(rawValErr, fmt.Errorf("bad key %s", c.APIKey))
			},
		}

		err := config.Load(&cfg)
		assertNoSecretLeak(t, err, secret)
		if _, ok := errors.AsType[validator.ValidationErrors](err); !ok {
			t.Fatalf("expected validator.ValidationErrors preserved in joined error, got: %v", err)
		}
	})

	t.Run("single wrapped validator.ValidationErrors", func(t *testing.T) {
		cfg := sensitiveConfig{
			APIKey: secret,
			CustomCheck: func(*sensitiveConfig) error {
				return fmt.Errorf("custom check failed: %w", rawValErr)
			},
		}

		err := config.Load(&cfg)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if _, ok := errors.AsType[validator.ValidationErrors](err); !ok {
			t.Fatalf("expected wrapped validator.ValidationErrors preserved, got: %v", err)
		}
	})
}

func TestLoad_RejectsNarrowingIntegerOverflow(t *testing.T) {
	type narrowIntConfig struct {
		Workers    uint8  `koanf:"workers"`
		Port       uint16 `koanf:"port"`
		Offset     int8   `koanf:"offset"`
		Limit      int64  `koanf:"limit"`
		SecretCode uint8  `koanf:"secret-code" sensitive:"true"`
	}

	t.Run("rejects YAML narrowing overflow with field and source attribution", func(t *testing.T) {
		cases := []struct {
			name  string
			yaml  string
			field string
		}{
			{
				name:  "uint8 overflow from YAML",
				yaml:  "workers: 300\n",
				field: "workers",
			},
			{
				name:  "uint16 overflow from YAML",
				yaml:  "port: 70000\n",
				field: "port",
			},
			{
				name:  "negative value into uint8 from YAML",
				yaml:  "workers: -1\n",
				field: "workers",
			},
			{
				name:  "int8 positive overflow from YAML",
				yaml:  "offset: 128\n",
				field: "offset",
			},
			{
				name:  "int8 negative overflow from YAML",
				yaml:  "offset: -129\n",
				field: "offset",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "overflow.yaml")
				if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
					t.Fatalf("write yaml: %v", err)
				}

				var cfg narrowIntConfig
				err := config.Load(&cfg, config.WithFile(path))
				if err == nil {
					t.Fatalf("expected overflow decode error for %s, got nil (cfg=%+v)", tc.name, cfg)
				}
				fe, ok := errors.AsType[*config.FieldError](err)
				if !ok {
					t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
				}
				if fe.Stage != config.StageDecode {
					t.Errorf("Stage = %q, want %q", fe.Stage, config.StageDecode)
				}
				if fe.Field != tc.field {
					t.Errorf("Field = %q, want %q", fe.Field, tc.field)
				}
				if fe.Source.Layer != config.LayerYAML || fe.Source.File != path {
					t.Errorf("Source = %+v, want YAML %s", fe.Source, path)
				}
			})
		}
	})

	t.Run("rejects override uint64-to-int64 and float-to-uint8 overflow", func(t *testing.T) {
		var cfg1 narrowIntConfig
		err := config.Load(&cfg1, config.WithOverrides(map[string]any{
			"limit": uint64(math.MaxUint64),
		}))
		if err == nil {
			t.Fatalf("expected uint64->int64 overflow error, got nil (limit=%d)", cfg1.Limit)
		}

		var cfg2 narrowIntConfig
		err = config.Load(&cfg2, config.WithOverrides(map[string]any{
			"workers": 300.0,
		}))
		if err == nil {
			t.Fatalf("expected float->uint8 overflow error, got nil (workers=%d)", cfg2.Workers)
		}
	})

	t.Run("rejects override json.Number narrowing overflow and preserves redaction", func(t *testing.T) {
		cases := []struct {
			name  string
			key   string
			val   json.Number
			field string
		}{
			{
				name:  "uint8 decimal overflow",
				key:   "workers",
				val:   json.Number("300"),
				field: "workers",
			},
			{
				name:  "uint8 hex overflow",
				key:   "workers",
				val:   json.Number("0x100"),
				field: "workers",
			},
			{
				name:  "uint16 overflow",
				key:   "port",
				val:   json.Number("70000"),
				field: "port",
			},
			{
				name:  "int8 positive overflow",
				key:   "offset",
				val:   json.Number("128"),
				field: "offset",
			},
			{
				name:  "int8 negative overflow",
				key:   "offset",
				val:   json.Number("-129"),
				field: "offset",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var cfg narrowIntConfig
				err := config.Load(&cfg, config.WithOverrides(map[string]any{
					tc.key: tc.val,
				}))
				if err == nil {
					t.Fatalf("expected overflow decode error for json.Number(%q), got nil (cfg=%+v)", tc.val, cfg)
				}
				fe, ok := errors.AsType[*config.FieldError](err)
				if !ok {
					t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
				}
				if fe.Stage != config.StageDecode {
					t.Errorf("Stage = %q, want %q", fe.Stage, config.StageDecode)
				}
				if fe.Field != tc.field {
					t.Errorf("Field = %q, want %q", fe.Field, tc.field)
				}
				if fe.Source.Layer != config.LayerOverride {
					t.Errorf("Source.Layer = %q, want %q", fe.Source.Layer, config.LayerOverride)
				}
			})
		}

		var secretCfg narrowIntConfig
		err := config.Load(&secretCfg, config.WithOverrides(map[string]any{
			"secret-code": json.Number("98765"),
		}))
		assertNoSecretLeak(t, err, "98765")

		var validCfg narrowIntConfig
		if err := config.Load(&validCfg, config.WithOverrides(map[string]any{
			"workers": json.Number("255"),
			"port":    json.Number("65535"),
			"offset":  json.Number("-128"),
			"limit":   json.Number("9223372036854775807"),
		})); err != nil {
			t.Fatalf("expected valid json.Number boundary values to succeed, got: %v", err)
		}
		if validCfg.Workers != 255 || validCfg.Port != 65535 || validCfg.Offset != -128 || validCfg.Limit != math.MaxInt64 {
			t.Fatalf("unexpected decoded json.Number values: %+v", validCfg)
		}
	})

	t.Run("redacts overflow value on sensitive narrow integer field", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret-overflow.yaml")
		if err := os.WriteFile(path, []byte("secret-code: 98765\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		var cfg narrowIntConfig
		err := config.Load(&cfg, config.WithFile(path))
		assertNoSecretLeak(t, err, "98765")

		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok || !fe.Sensitive || fe.Field != "secret-code" {
			t.Fatalf("unexpected FieldError: %+v", fe)
		}
	})

	t.Run("accepts exact boundary values", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "bounds.yaml")
		if err := os.WriteFile(path, []byte("workers: 255\nport: 65535\noffset: -128\nlimit: 9223372036854775807\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		var cfg narrowIntConfig
		if err := config.Load(&cfg, config.WithFile(path)); err != nil {
			t.Fatalf("expected valid boundary values to succeed, got: %v", err)
		}
		if cfg.Workers != 255 || cfg.Port != 65535 || cfg.Offset != -128 || cfg.Limit != math.MaxInt64 {
			t.Fatalf("unexpected decoded values: %+v", cfg)
		}
	})
}

type cyclicDefaultConfig struct {
	Meta map[string]any `koanf:"meta"`
}

func (c *cyclicDefaultConfig) Validate() error {
	if s, ok := c.Meta["secret"].(struct {
		Token string `koanf:"token" sensitive:"true"`
	}); ok {
		return fmt.Errorf("cyclic secret failed: %s", s.Token)
	}
	return nil
}

func TestNewSnapshotAndLoad_HandlesCyclicMapsAndSlices(t *testing.T) {
	t.Run("NewSnapshot truncates cyclic map and slice without stack overflow while preserving DAG and sub-slices", func(t *testing.T) {
		type secretEntry struct {
			Token string `koanf:"token" sensitive:"true"`
		}
		type containerConfig struct {
			CyclicMap   map[string]any `koanf:"cyclic-map"`
			CyclicSlice []any          `koanf:"cyclic-slice"`
			SubSlice    []any          `koanf:"sub-slice"`
			SharedA     map[string]any `koanf:"shared-a"`
			SharedB     map[string]any `koanf:"shared-b"`
		}

		const secret = "cyclic-container-secret-888"

		cm := map[string]any{
			"cred": secretEntry{Token: secret},
		}
		cm["self"] = cm

		cs := make([]any, 2)
		cs[0] = "ok"
		cs[1] = cs

		sub := make([]any, 2)
		sub[0] = "head"
		sub[1] = sub[:1]

		shared := map[string]any{"k": "v"}

		cfg := containerConfig{
			CyclicMap:   cm,
			CyclicSlice: cs,
			SubSlice:    sub,
			SharedA:     shared,
			SharedB:     shared,
		}

		snap, err := config.NewSnapshot(&cfg)
		if err != nil {
			t.Fatalf("NewSnapshot error: %v", err)
		}
		jsonStr := snap.String()
		if strings.Contains(jsonStr, secret) {
			t.Fatalf("snapshot leaked secret in cyclic map: %s", jsonStr)
		}

		m := snap.Map()
		cmOut, ok := m["cyclic-map"].(map[string]any)
		if !ok {
			t.Fatalf("cyclic-map = %#v, want map[string]any", m["cyclic-map"])
		}
		if cmOut["self"] != nil {
			t.Errorf("cyclic-map.self = %#v, want nil truncation", cmOut["self"])
		}
		if cred, ok := cmOut["cred"].(map[string]any); !ok || cred["token"] != config.RedactedValue {
			t.Errorf("cyclic-map.cred = %#v, want redacted token", cmOut["cred"])
		}

		csOut, ok := m["cyclic-slice"].([]any)
		if !ok || len(csOut) != 2 || csOut[0] != "ok" || csOut[1] != nil {
			t.Errorf("cyclic-slice = %#v, want [\"ok\", nil]", m["cyclic-slice"])
		}

		subOut, ok := m["sub-slice"].([]any)
		if !ok || len(subOut) != 2 || subOut[0] != "head" {
			t.Fatalf("sub-slice = %#v, want [\"head\", [\"head\"]]", m["sub-slice"])
		}
		nestedSub, ok := subOut[1].([]any)
		if !ok || len(nestedSub) != 1 || nestedSub[0] != "head" {
			t.Errorf("sub-slice[1] = %#v, want [\"head\"]", subOut[1])
		}

		sharedA, okA := m["shared-a"].(map[string]any)
		sharedB, okB := m["shared-b"].(map[string]any)
		if !okA || !okB || sharedA["k"] != "v" || sharedB["k"] != "v" {
			t.Errorf("shared DAG maps truncated unexpectedly: A=%#v B=%#v", m["shared-a"], m["shared-b"])
		}
	})

	t.Run("Load collects secrets from cyclic default map without stack overflow", func(t *testing.T) {
		const secret = "cyclic-default-secret-999"
		cm := map[string]any{
			"secret": struct {
				Token string `koanf:"token" sensitive:"true"`
			}{Token: secret},
		}
		cm["self"] = cm

		cfg := cyclicDefaultConfig{Meta: cm}
		err := config.Load(&cfg)
		assertNoSecretLeak(t, err, secret)
	})
}

type sensitiveTextMarshalerValue struct {
	Host     string `koanf:"host"`
	Password string `koanf:"password" sensitive:"true"`
}

func (s sensitiveTextMarshalerValue) MarshalText() ([]byte, error) {
	return []byte(s.Host + ":" + s.Password), nil
}

type sensitiveTextMarshalerPtr struct {
	User  string `koanf:"user"`
	Token string `koanf:"token" sensitive:"true"`
}

func (s *sensitiveTextMarshalerPtr) MarshalText() ([]byte, error) {
	return []byte(s.User + ":" + s.Token), nil
}

type sensitiveNestedTextWrapper struct {
	Endpoint string `koanf:"endpoint"`
	Auth     struct {
		Secret string `koanf:"secret" sensitive:"true"`
	} `koanf:"auth"`
}

func (w sensitiveNestedTextWrapper) MarshalText() ([]byte, error) {
	return []byte(w.Endpoint + "@" + w.Auth.Secret), nil
}

func TestNewSnapshot_RedactsNestedTextMarshalerStructWithSensitiveFields(t *testing.T) {
	const (
		valSecret    = "val-tm-secret-111"
		ptrSecret    = "ptr-tm-secret-222"
		nestedSecret = "nested-tm-secret-333"
	)

	type appConfig struct {
		ValTM    sensitiveTextMarshalerValue            `koanf:"val-tm"`
		PtrTM    sensitiveTextMarshalerPtr              `koanf:"ptr-tm"`
		NestedTM sensitiveNestedTextWrapper             `koanf:"nested-tm"`
		PlainTM  ptrTextValue                           `koanf:"plain-tm"`
		Mapped   map[string]sensitiveTextMarshalerValue `koanf:"mapped"`
	}

	var cfg appConfig
	cfg.ValTM = sensitiveTextMarshalerValue{Host: "db.local", Password: valSecret}
	cfg.PtrTM = sensitiveTextMarshalerPtr{User: "admin", Token: ptrSecret}
	cfg.NestedTM.Endpoint = "cache.local"
	cfg.NestedTM.Auth.Secret = nestedSecret
	cfg.PlainTM = ptrTextValue{raw: "plain-text-ok"}
	cfg.Mapped = map[string]sensitiveTextMarshalerValue{
		"primary": {Host: "m.local", Password: valSecret},
	}

	snap, err := config.NewSnapshot(&cfg)
	if err != nil {
		t.Fatalf("NewSnapshot() error: %v", err)
	}

	jsonBytes, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("MarshalJSON() error: %v", err)
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("startup", slog.Any("config", snap))

	for _, output := range []struct {
		name string
		text string
	}{
		{"String", snap.String()},
		{"MarshalJSON", string(jsonBytes)},
		{"LogValue", logBuf.String()},
	} {
		for _, secret := range []string{valSecret, ptrSecret, nestedSecret} {
			if strings.Contains(output.text, secret) {
				t.Errorf("%s leaked sensitive TextMarshaler secret %q: %s", output.name, secret, output.text)
			}
		}
	}

	m := snap.Map()
	valMap, ok := m["val-tm"].(map[string]any)
	if !ok || valMap["host"] != "db.local" || valMap["password"] != config.RedactedValue {
		t.Errorf("val-tm = %#v, want redacted struct map", m["val-tm"])
	}
	ptrMap, ok := m["ptr-tm"].(map[string]any)
	if !ok || ptrMap["user"] != "admin" || ptrMap["token"] != config.RedactedValue {
		t.Errorf("ptr-tm = %#v, want redacted struct map", m["ptr-tm"])
	}
	nestedMap, ok := m["nested-tm"].(map[string]any)
	if !ok || nestedMap["endpoint"] != "cache.local" {
		t.Fatalf("nested-tm = %#v, want redacted nested struct map", m["nested-tm"])
	}
	authMap, ok := nestedMap["auth"].(map[string]any)
	if !ok || authMap["secret"] != config.RedactedValue {
		t.Errorf("nested-tm.auth = %#v, want redacted secret", nestedMap["auth"])
	}
	if m["plain-tm"] != "plain-text-ok" {
		t.Errorf("plain-tm = %#v, want %q", m["plain-tm"], "plain-text-ok")
	}
	mapped, ok := m["mapped"].(map[string]any)
	if !ok {
		t.Fatalf("mapped = %#v, want map", m["mapped"])
	}
	primary, ok := mapped["primary"].(map[string]any)
	if !ok || primary["host"] != "m.local" || primary["password"] != config.RedactedValue {
		t.Errorf("mapped.primary = %#v, want redacted struct map", mapped["primary"])
	}
}

func TestLoad_PreservesUnoverriddenDefaultFieldsInMapEntries(t *testing.T) {
	type tlsOpts struct {
		Enabled bool   `koanf:"enabled"`
		Cert    string `koanf:"cert"`
	}
	type squashedMeta struct {
		Region string `koanf:"region"`
		Zone   string `koanf:"zone"`
	}
	type backendCfg struct {
		squashedMeta `koanf:",squash"`
		Host         string            `koanf:"host"`
		Port         int               `koanf:"port"`
		TLS          *tlsOpts          `koanf:"tls"`
		Labels       map[string]string `koanf:"labels"`
		Ignored      string            `koanf:"-"`
	}
	type appConfig struct {
		Backends map[string]backendCfg  `koanf:"backends"`
		Ptrs     map[string]*backendCfg `koanf:"ptrs"`
	}

	t.Run("preserves unset fields and supports explicit zero values and nested merges", func(t *testing.T) {
		cfg := appConfig{
			Backends: map[string]backendCfg{
				"worker": {
					squashedMeta: squashedMeta{Region: "ap-east", Zone: "az1"},
					Host:         "127.0.0.1",
					Port:         8080,
					TLS:          &tlsOpts{Enabled: true, Cert: "worker.pem"},
					Labels:       map[string]string{"env": "prod", "tier": "core"},
					Ignored:      "keep-ignored",
				},
				"untouched": {
					Host: "10.0.0.1",
					Port: 7070,
				},
			},
			Ptrs: map[string]*backendCfg{
				"primary": {Host: "db.internal", Port: 3306},
				"drop":    {Host: "old.internal", Port: 3307},
			},
		}

		err := config.Load(&cfg, config.WithOverrides(map[string]any{
			"backends.worker.port":        9090,
			"backends.worker.zone":        "az2",
			"backends.worker.tls.enabled": false,
			"backends.worker.labels.tier": "edge",
			"ptrs.primary.port":           3308,
			"ptrs.drop":                   nil,
		}))
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}

		worker := cfg.Backends["worker"]
		if worker.Host != "127.0.0.1" {
			t.Errorf("backends.worker.host = %q, want %q", worker.Host, "127.0.0.1")
		}
		if worker.Port != 9090 {
			t.Errorf("backends.worker.port = %d, want 9090", worker.Port)
		}
		if worker.Region != "ap-east" || worker.Zone != "az2" {
			t.Errorf("backends.worker squashed = (%q, %q), want (ap-east, az2)", worker.Region, worker.Zone)
		}
		if worker.TLS == nil || worker.TLS.Enabled || worker.TLS.Cert != "worker.pem" {
			t.Errorf("backends.worker.tls = %+v, want {Enabled:false Cert:worker.pem}", worker.TLS)
		}
		if worker.Labels["env"] != "prod" || worker.Labels["tier"] != "edge" {
			t.Errorf("backends.worker.labels = %+v, want env=prod tier=edge", worker.Labels)
		}
		if worker.Ignored != "keep-ignored" {
			t.Errorf("backends.worker.Ignored = %q, want %q", worker.Ignored, "keep-ignored")
		}
		if cfg.Backends["untouched"].Host != "10.0.0.1" || cfg.Backends["untouched"].Port != 7070 {
			t.Errorf("backends.untouched = %+v, want untouched defaults", cfg.Backends["untouched"])
		}
		if cfg.Ptrs["primary"] == nil || cfg.Ptrs["primary"].Host != "db.internal" || cfg.Ptrs["primary"].Port != 3308 {
			t.Errorf("ptrs.primary = %+v, want Host=db.internal Port=3308", cfg.Ptrs["primary"])
		}
		if cfg.Ptrs["drop"] != nil {
			t.Errorf("ptrs.drop = %+v, want nil", cfg.Ptrs["drop"])
		}
	})

	t.Run("explicit empty string override clears default field while keeping siblings", func(t *testing.T) {
		cfg := appConfig{
			Backends: map[string]backendCfg{
				"worker": {Host: "127.0.0.1", Port: 8080},
			},
		}
		if err := config.Load(&cfg, config.WithOverrides(map[string]any{
			"backends.worker.host": "",
		})); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.Backends["worker"].Host != "" || cfg.Backends["worker"].Port != 8080 {
			t.Errorf("backends.worker = %+v, want Host='' Port=8080", cfg.Backends["worker"])
		}
	})

	t.Run("merges default, YAML, and override layers and preserves decode error field path", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "backends.yaml")
		if err := os.WriteFile(yamlPath, []byte("backends:\n  worker:\n    region: us-west\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		cfg := appConfig{
			Backends: map[string]backendCfg{
				"worker": {
					squashedMeta: squashedMeta{Region: "ap-east", Zone: "az1"},
					Host:         "127.0.0.1",
					Port:         8080,
				},
			},
		}
		if err := config.Load(&cfg, config.WithFile(yamlPath), config.WithOverrides(map[string]any{
			"backends.worker.port": 9091,
		})); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		w := cfg.Backends["worker"]
		if w.Host != "127.0.0.1" || w.Port != 9091 || w.Region != "us-west" || w.Zone != "az1" {
			t.Errorf("backends.worker = %+v, want Host=127.0.0.1 Port=9091 Region=us-west Zone=az1", w)
		}

		bad := appConfig{
			Backends: map[string]backendCfg{
				"worker": {Host: "127.0.0.1", Port: 8080},
			},
		}
		err := config.Load(&bad, config.WithOverrides(map[string]any{
			"backends.worker.port": "not-a-port",
		}))
		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok || fe.Field != "backends.worker.port" {
			t.Fatalf("decode error = %v, want FieldError for backends.worker.port", err)
		}
	})
}

type valueRecvEmbeddedOpts struct {
	calls *int   `koanf:"-"`
	Name  string `koanf:"name"`
}

func (o valueRecvEmbeddedOpts) Validate() error {
	if o.calls != nil {
		*o.calls++
	}
	if o.Name == "bad" {
		return errors.New("bad name")
	}
	return nil
}

type ptrRecvEmbeddedOpts struct {
	calls *int   `koanf:"-"`
	Name  string `koanf:"name"`
}

func (o *ptrRecvEmbeddedOpts) Validate() error {
	if o.calls != nil {
		*o.calls++
	}
	return nil
}

type directWithNilEmbeddedConfig struct {
	*valueRecvEmbeddedOpts `koanf:"opts"`
	directCalls            *int `koanf:"-"`
}

func (c *directWithNilEmbeddedConfig) Validate() error {
	if c.directCalls != nil {
		*c.directCalls++
	}
	return nil
}

func TestLoad_SkipsNilAnonymousEmbeddedPromotedValidator(t *testing.T) {
	t.Run("nil anonymous embedded pointer with value-receiver Validate does not panic", func(t *testing.T) {
		type cfgType struct {
			*valueRecvEmbeddedOpts `koanf:"opts"`
			Other                  string `koanf:"other"`
		}

		var cfg cfgType
		if err := config.Load(&cfg, config.WithOverrides(map[string]any{"other": "ok"})); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
	})

	t.Run("nil anonymous embedded pointer with pointer-receiver Validate is skipped", func(t *testing.T) {
		type cfgType struct {
			*ptrRecvEmbeddedOpts `koanf:"opts"`
			Other                string `koanf:"other"`
		}

		var cfg cfgType
		if err := config.Load(&cfg, config.WithOverrides(map[string]any{"other": "ok"})); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
	})

	t.Run("non-nil anonymous embedded pointer Validate runs once", func(t *testing.T) {
		type cfgType struct {
			*valueRecvEmbeddedOpts `koanf:"opts"`
		}

		calls := 0
		cfg := cfgType{
			valueRecvEmbeddedOpts: &valueRecvEmbeddedOpts{calls: &calls, Name: "ok"},
		}
		if err := config.Load(&cfg); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if calls != 1 {
			t.Fatalf("embedded Validate calls = %d, want 1", calls)
		}
	})

	t.Run("outer direct Validate still runs when anonymous embedded pointer is nil", func(t *testing.T) {
		directCalls := 0
		cfg := directWithNilEmbeddedConfig{
			valueRecvEmbeddedOpts: nil,
			directCalls:           &directCalls,
		}
		if err := config.Load(&cfg); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if directCalls != 1 {
			t.Fatalf("direct Validate calls = %d, want 1", directCalls)
		}
	})

	t.Run("anonymous embedded interface holding untyped nil or typed-nil pointer does not panic", func(t *testing.T) {
		type cfgType struct {
			config.Validator
			Other string `koanf:"other"`
		}

		untypedNil := cfgType{Validator: nil}
		if err := config.Load(&untypedNil, config.WithOverrides(map[string]any{"other": "ok"})); err != nil {
			t.Fatalf("Load() untyped nil interface unexpected error: %v", err)
		}

		var nilOpts *valueRecvEmbeddedOpts
		typedNil := cfgType{Validator: nilOpts}
		if err := config.Load(&typedNil, config.WithOverrides(map[string]any{"other": "ok"})); err != nil {
			t.Fatalf("Load() typed-nil interface unexpected error: %v", err)
		}

		calls := 0
		valid := cfgType{Validator: &valueRecvEmbeddedOpts{calls: &calls, Name: "ok"}}
		if err := config.Load(&valid); err != nil {
			t.Fatalf("Load() non-nil interface unexpected error: %v", err)
		}
		if calls != 1 {
			t.Fatalf("non-nil interface Validate calls = %d, want 1", calls)
		}
	})
}

type quotedSecretConfig struct {
	PrivateKey string `koanf:"private-key" sensitive:"true"`
}

func (c *quotedSecretConfig) Validate() error {
	inner := fmt.Errorf("invalid private key %q", c.PrivateKey)
	return fmt.Errorf("tls setup failed: %w", inner)
}

func TestLoad_RedactsQuotedEscapedMultilineSecretsInErrors(t *testing.T) {
	const pemKey = "-----BEGIN PRIVATE KEY-----\nSUPER-SECRET-PEM-BODY-\"QUOTED\"\\END\n-----END PRIVATE KEY-----"
	cfg := quotedSecretConfig{PrivateKey: pemKey}

	err := config.Load(&cfg)
	if err == nil {
		t.Fatal("expected custom validation error, got nil")
	}
	fe, ok := errors.AsType[*config.FieldError](err)
	if !ok {
		t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
	}

	unwrapped := errors.Unwrap(fe)
	if unwrapped == nil {
		t.Fatalf("expected unwrapped cause error, got nil")
	}

	for _, check := range []struct {
		name string
		text string
	}{
		{"summary", err.Error()},
		{"cause", unwrapped.Error()},
	} {
		if strings.Contains(check.text, "SUPER-SECRET-PEM-BODY") {
			t.Errorf("%s leaked quoted multiline secret: %s", check.name, check.text)
		}
		if !strings.Contains(check.text, config.RedactedValue) {
			t.Errorf("%s missing %s: %s", check.name, config.RedactedValue, check.text)
		}
	}
}

func TestLoad_OverridePrecedesInvalidEnvAndKeepsUnknownEnvCheck(t *testing.T) {
	type httpSub struct {
		Timeout time.Duration `koanf:"timeout"`
	}
	type cfgType struct {
		Timeout time.Duration `koanf:"timeout"`
		Other   string        `koanf:"other"`
		HTTP    *httpSub      `koanf:"http"`
	}

	t.Run("override recovers from invalid duration in env", func(t *testing.T) {
		t.Setenv("ENV_PREC_TIMEOUT", "not-a-duration")

		var cfg cfgType
		err := config.Load(
			&cfg,
			config.WithEnvPrefix("env-prec"),
			config.WithOverrides(map[string]any{"timeout": "5s"}),
		)
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.Timeout != 5*time.Second {
			t.Errorf("Timeout = %v, want 5s", cfg.Timeout)
		}
	})

	t.Run("nested map override recovers from invalid nested env parse", func(t *testing.T) {
		t.Setenv("ENV_PREC_HTTP_TIMEOUT", "bad-nested-duration")

		var cfg cfgType
		err := config.Load(
			&cfg,
			config.WithEnvPrefix("env-prec"),
			config.WithOverrides(map[string]any{
				"http": map[string]any{"timeout": "3s"},
			}),
		)
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.HTTP == nil || cfg.HTTP.Timeout != 3*time.Second {
			t.Errorf("HTTP = %+v, want Timeout=3s", cfg.HTTP)
		}
	})

	t.Run("parent nil override suppresses invalid nested env parse", func(t *testing.T) {
		t.Setenv("ENV_PREC_HTTP_TIMEOUT", "bad-nested-duration")

		cfg := cfgType{HTTP: &httpSub{Timeout: time.Second}}
		err := config.Load(
			&cfg,
			config.WithEnvPrefix("env-prec"),
			config.WithOverrides(map[string]any{"http": nil}),
		)
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.HTTP != nil {
			t.Errorf("HTTP = %+v, want nil", cfg.HTTP)
		}
	})

	t.Run("non-overridden invalid env still fails with env source", func(t *testing.T) {
		t.Setenv("ENV_PREC_TIMEOUT", "still-bad")

		var cfg cfgType
		err := config.Load(
			&cfg,
			config.WithEnvPrefix("env-prec"),
			config.WithOverrides(map[string]any{"other": "ok"}),
		)
		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %v", err)
		}
		if fe.Field != "timeout" || fe.Source.Layer != config.LayerEnv || fe.Source.Key != "ENV_PREC_TIMEOUT" {
			t.Errorf("FieldError = %+v, want field=timeout env ENV_PREC_TIMEOUT", fe)
		}
	})

	t.Run("unknown prefixed env is still rejected when override is provided", func(t *testing.T) {
		t.Setenv("ENV_PREC_TIMEOUT", "not-a-duration")
		t.Setenv("ENV_PREC_UNKNOWN", "1")

		var cfg cfgType
		err := config.Load(
			&cfg,
			config.WithEnvPrefix("env-prec"),
			config.WithOverrides(map[string]any{"timeout": "5s"}),
		)
		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError for unknown env, got %v", err)
		}
		if fe.Source.Layer != config.LayerEnv || fe.Source.Key != "ENV_PREC_UNKNOWN" {
			t.Errorf("FieldError = %+v, want unknown env ENV_PREC_UNKNOWN", fe)
		}
	})
}

type parsedTextCredential struct {
	User  string
	Token string `sensitive:"true"`
}

func (c *parsedTextCredential) UnmarshalText(text []byte) error {
	user, tok, ok := strings.Cut(string(text), ":")
	if !ok {
		return errors.New("expected user:token")
	}
	c.User = user
	c.Token = tok
	return nil
}

type textCredConfig struct {
	Cred parsedTextCredential `koanf:"cred"`
}

func (c *textCredConfig) Validate() error {
	inner := fmt.Errorf("rejected credential token %s for user %s", c.Cred.Token, c.Cred.User)
	return fmt.Errorf("auth validation failed: %w", inner)
}

func TestLoad_RedactsSensitiveFieldsInsideTextUnmarshalerStruct(t *testing.T) {
	const secretToken = "text-unmarshaler-secret-token-888"

	var cfg textCredConfig
	err := config.Load(&cfg, config.WithOverrides(map[string]any{
		"cred": "alice:" + secretToken,
	}))
	if err == nil {
		t.Fatal("expected custom validation error, got nil")
	}
	fe, ok := errors.AsType[*config.FieldError](err)
	if !ok {
		t.Fatalf("expected *config.FieldError, got %T: %v", err, err)
	}
	unwrapped := errors.Unwrap(fe)
	if unwrapped == nil {
		t.Fatal("expected unwrapped cause error, got nil")
	}

	for _, check := range []struct {
		name string
		text string
	}{
		{"summary", err.Error()},
		{"cause", unwrapped.Error()},
	} {
		if strings.Contains(check.text, secretToken) {
			t.Errorf("%s leaked sensitive field from TextUnmarshaler struct: %s", check.name, check.text)
		}
		if !strings.Contains(check.text, config.RedactedValue) {
			t.Errorf("%s missing %s: %s", check.name, config.RedactedValue, check.text)
		}
	}
}

func TestLoad_ReplacingSliceDecodesElementsFromZero(t *testing.T) {
	type backendItem struct {
		Name  string `koanf:"name"`
		Token string `koanf:"token"`
	}
	type clusterCfg struct {
		Nodes []backendItem `koanf:"nodes"`
	}
	type cfgType struct {
		Backends  []backendItem `koanf:"backends"`
		Untouched []backendItem `koanf:"untouched"`
		Cluster   clusterCfg    `koanf:"cluster"`
	}

	cfg := cfgType{
		Backends: []backendItem{
			{Name: "old-primary", Token: "old-secret-1"},
			{Name: "old-secondary", Token: "old-secret-2"},
		},
		Untouched: []backendItem{
			{Name: "keep", Token: "keep-secret"},
		},
		Cluster: clusterCfg{
			Nodes: []backendItem{
				{Name: "old-node", Token: "old-node-secret"},
			},
		},
	}

	err := config.Load(&cfg, config.WithOverrides(map[string]any{
		"backends": []any{
			map[string]any{"name": "new-primary"},
		},
		"cluster.nodes": []any{
			map[string]any{"name": "new-node"},
		},
	}))
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if len(cfg.Backends) != 1 || cfg.Backends[0].Name != "new-primary" || cfg.Backends[0].Token != "" {
		t.Errorf("Backends = %+v, want [{Name:new-primary Token:''}]", cfg.Backends)
	}
	if len(cfg.Cluster.Nodes) != 1 || cfg.Cluster.Nodes[0].Name != "new-node" || cfg.Cluster.Nodes[0].Token != "" {
		t.Errorf("Cluster.Nodes = %+v, want [{Name:new-node Token:''}]", cfg.Cluster.Nodes)
	}
	if len(cfg.Untouched) != 1 || cfg.Untouched[0].Name != "keep" || cfg.Untouched[0].Token != "keep-secret" {
		t.Errorf("Untouched = %+v, want defaults preserved", cfg.Untouched)
	}
}

func TestLoad_ExplicitNilClearsPrefilledOptionalPointer(t *testing.T) {
	type metricsCfg struct {
		Addr string `koanf:"addr"`
	}
	type nestedCfg struct {
		TLS *metricsCfg `koanf:"tls"`
	}
	type cfgType struct {
		Metrics *metricsCfg `koanf:"metrics"`
		Keep    *metricsCfg `koanf:"keep"`
		Nested  nestedCfg   `koanf:"nested"`
	}

	t.Run("override nil clears prefilled pointers while absent key keeps default", func(t *testing.T) {
		cfg := cfgType{
			Metrics: &metricsCfg{Addr: ":9090"},
			Keep:    &metricsCfg{Addr: ":9091"},
			Nested:  nestedCfg{TLS: &metricsCfg{Addr: ":9443"}},
		}
		if err := config.Load(&cfg, config.WithOverrides(map[string]any{
			"metrics":    nil,
			"nested.tls": nil,
		})); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.Metrics != nil {
			t.Errorf("Metrics = %+v, want nil", cfg.Metrics)
		}
		if cfg.Nested.TLS != nil {
			t.Errorf("Nested.TLS = %+v, want nil", cfg.Nested.TLS)
		}
		if cfg.Keep == nil || cfg.Keep.Addr != ":9091" {
			t.Errorf("Keep = %+v, want Addr=:9091", cfg.Keep)
		}
	})

	t.Run("YAML null clears prefilled pointer", func(t *testing.T) {
		dir := t.TempDir()
		yamlPath := filepath.Join(dir, "null.yaml")
		if err := os.WriteFile(yamlPath, []byte("metrics: null\n"), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}

		cfg := cfgType{
			Metrics: &metricsCfg{Addr: ":9090"},
		}
		if err := config.Load(&cfg, config.WithFile(yamlPath)); err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.Metrics != nil {
			t.Errorf("Metrics = %+v, want nil", cfg.Metrics)
		}
	})
}

type limitRule struct {
	Limit int `koanf:"limit"`
}

func (r limitRule) Validate() error {
	if r.Limit < 0 {
		return fmt.Errorf("limit must be non-negative, got %d", r.Limit)
	}
	return nil
}

func TestLoad_CustomValidateRecursesNestedContainers(t *testing.T) {
	type cfgType struct {
		Rules  map[string][]limitRule          `koanf:"rules"`
		Matrix [][]limitRule                   `koanf:"matrix"`
		Groups map[string]map[string]limitRule `koanf:"groups"`
		Stages []map[string]limitRule          `koanf:"stages"`
	}

	var cfg cfgType
	err := config.Load(&cfg, config.WithOverrides(map[string]any{
		"rules": map[string]any{
			"default": []any{map[string]any{"limit": -1}},
		},
		"matrix": []any{
			[]any{map[string]any{"limit": 1}, map[string]any{"limit": -2}},
		},
		"groups": map[string]any{
			"us": map[string]any{
				"edge": map[string]any{"limit": -3},
			},
		},
		"stages": []any{
			map[string]any{
				"primary": map[string]any{"limit": -4},
			},
		},
	}))
	if err == nil {
		t.Fatal("expected custom validation error, got nil")
	}
	cfgErr, ok := errors.AsType[*config.Error](err)
	if !ok || cfgErr.Stage != config.StageCustomValidate {
		t.Fatalf("expected StageCustomValidate *config.Error, got %v", err)
	}

	gotFields := make(map[string]config.Source, len(cfgErr.Errors))
	for _, fe := range cfgErr.Errors {
		gotFields[fe.Field] = fe.Source
	}

	for _, wantField := range []string{
		"rules.default[0]",
		"matrix[0][1]",
		"groups.us.edge",
		"stages[0].primary",
	} {
		src, exists := gotFields[wantField]
		if !exists {
			t.Errorf("missing validation error for %q; got %+v", wantField, gotFields)
			continue
		}
		if src.Layer != config.LayerOverride {
			t.Errorf("field %q source = %+v, want LayerOverride", wantField, src)
		}
	}
}

type echoingSecretToken string

func (s *echoingSecretToken) UnmarshalText(text []byte) error {
	val := string(text)
	if !strings.HasPrefix(val, "ok:") {
		return fmt.Errorf("malformed token %q", val)
	}
	*s = echoingSecretToken(val)
	return nil
}

func TestLoad_NestedContainersDecodeErrorRedactsSensitiveFields(t *testing.T) {
	type credential struct {
		Name   string             `koanf:"name"`
		Secret echoingSecretToken `koanf:"secret" sensitive:"true"`
	}
	type cfgType struct {
		ByEnv  map[string][]credential          `koanf:"by-env"`
		Matrix [][]credential                   `koanf:"matrix"`
		Groups map[string]map[string]credential `koanf:"groups"`
		Stages []map[string]credential          `koanf:"stages"`
	}

	cases := []struct {
		name      string
		yaml      string
		secret    string
		wantField string
	}{
		{
			name:      "map of slice of struct",
			yaml:      "by-env:\n  prod:\n    - name: primary\n      secret: bad-by-env-secret-111\n",
			secret:    "bad-by-env-secret-111",
			wantField: "by-env.prod[0].secret",
		},
		{
			name:      "slice of slice of struct",
			yaml:      "matrix:\n  - - name: cell\n      secret: bad-matrix-secret-222\n",
			secret:    "bad-matrix-secret-222",
			wantField: "matrix[0][0].secret",
		},
		{
			name:      "map of map of struct",
			yaml:      "groups:\n  us:\n    edge:\n      name: edge\n      secret: bad-groups-secret-333\n",
			secret:    "bad-groups-secret-333",
			wantField: "groups.us.edge.secret",
		},
		{
			name:      "slice of map of struct",
			yaml:      "stages:\n  - primary:\n      name: stage0\n      secret: bad-stages-secret-444\n",
			secret:    "bad-stages-secret-444",
			wantField: "stages[0].primary.secret",
		},
	}

	for _, tc := range cases {
		t.Run("YAML decode redacts "+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			yamlPath := filepath.Join(dir, "nested.yaml")
			if err := os.WriteFile(yamlPath, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write yaml: %v", err)
			}

			var cfg cfgType
			err := config.Load(&cfg, config.WithFile(yamlPath))
			if err == nil {
				t.Fatal("expected decode error, got nil")
			}
			cfgErr, ok := errors.AsType[*config.Error](err)
			if !ok || cfgErr.Stage != config.StageDecode {
				t.Fatalf("expected StageDecode *config.Error, got %v", err)
			}
			if strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("decode error leaked secret %q: %s", tc.secret, err.Error())
			}
			if len(cfgErr.Errors) != 1 {
				t.Fatalf("got %d FieldErrors, want 1: %+v", len(cfgErr.Errors), cfgErr.Errors)
			}
			fe := cfgErr.Errors[0]
			if fe.Field != tc.wantField || !fe.Sensitive || !strings.Contains(fe.Message, config.RedactedValue) {
				t.Fatalf("FieldError = %+v, want field=%q sensitive=true redacted message", fe, tc.wantField)
			}
		})
	}

	t.Run("non-sensitive error scrubs sibling sensitive raw value inside nested collection", func(t *testing.T) {
		type siblingCred struct {
			Secret string             `koanf:"secret" sensitive:"true"`
			Note   echoingSecretToken `koanf:"note"`
		}
		type siblingCfg struct {
			ByEnv map[string][]siblingCred `koanf:"by-env"`
		}

		const leakedSecret = "nested-sibling-secret-999"
		var cfg siblingCfg
		err := config.Load(&cfg, config.WithOverrides(map[string]any{
			"by-env": map[string]any{
				"prod": []map[string]any{
					{
						"secret": leakedSecret,
						"note":   leakedSecret,
					},
				},
			},
		}))
		if err == nil {
			t.Fatal("expected decode error, got nil")
		}
		if strings.Contains(err.Error(), leakedSecret) {
			t.Fatalf("decode error leaked raw sensitive value from nested collection: %s", err.Error())
		}
		if !strings.Contains(err.Error(), config.RedactedValue) {
			t.Fatalf("expected %s in scrubbed error, got: %s", config.RedactedValue, err.Error())
		}
	})

	t.Run("tag validation marks sensitive field inside nested collection", func(t *testing.T) {
		type validatedCred struct {
			Secret string `koanf:"secret" sensitive:"true" validate:"min=20"`
		}
		type validatedCfg struct {
			ByEnv map[string][]validatedCred `koanf:"by-env" validate:"dive,dive"`
		}

		var cfg validatedCfg
		err := config.Load(&cfg, config.WithOverrides(map[string]any{
			"by-env": map[string]any{
				"prod": []any{
					map[string]any{"secret": "short-secret"},
				},
			},
		}))
		if err == nil {
			t.Fatal("expected tag validation error, got nil")
		}
		fe, ok := errors.AsType[*config.FieldError](err)
		if !ok {
			t.Fatalf("expected *config.FieldError, got %v", err)
		}
		if fe.Field != "by-env.prod[0].secret" || !fe.Sensitive {
			t.Fatalf("FieldError = %+v, want field=by-env.prod[0].secret sensitive=true", fe)
		}
	})
}
