package config_test

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yuqianzhong/quay/config"
	"github.com/yuqianzhong/quay/log"
)

func TestSecretValue(t *testing.T) {
	const plaintext = "  sample\ncredential  "
	if got := config.Secret(plaintext).Value(); got != plaintext {
		t.Error("Value() did not preserve the original text")
	}
	if config.RedactedValue != "[REDACTED]" {
		t.Errorf("RedactedValue = %q", config.RedactedValue)
	}
}

func TestSecretRedactsOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		secret config.Secret
		want   string
	}{
		{"nonempty", "sample-credential", "[REDACTED]"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				stringer fmt.Stringer           = tc.secret
				goString fmt.GoStringer         = tc.secret
				valuer   slog.LogValuer         = tc.secret
				js       json.Marshaler         = tc.secret
				txt      encoding.TextMarshaler = tc.secret
			)
			if got := stringer.String(); got != tc.want {
				t.Errorf("String() = %q, want %q", got, tc.want)
			}
			if got := goString.GoString(); got != tc.want {
				t.Errorf("GoString() = %q, want %q", got, tc.want)
			}
			if got := valuer.LogValue(); !got.Equal(slog.StringValue(tc.want)) {
				t.Errorf("LogValue() = %v, want %q", got, tc.want)
			}
			if got, err := js.MarshalJSON(); err != nil || string(got) != fmt.Sprintf("%q", tc.want) {
				t.Errorf("MarshalJSON() = %s, %v", got, err)
			}
			if got, err := txt.MarshalText(); err != nil || string(got) != tc.want {
				t.Errorf("MarshalText() = %q, %v", got, err)
			}
		})
	}
}

func TestSecretDecodesOriginalText(t *testing.T) {
	var secret config.Secret
	var decoder encoding.TextUnmarshaler = &secret
	if err := decoder.UnmarshalText([]byte("  token  ")); err != nil || secret.Value() != "  token  " {
		t.Fatalf("UnmarshalText did not preserve whitespace: %v", err)
	}
	var cfg struct {
		File     config.Secret `koanf:"file"`
		Env      config.Secret `koanf:"env"`
		Override config.Secret `koanf:"override"`
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("file: yaml-credential\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUAYSECRET_ENV", "env-credential")
	err := config.Load(&cfg, config.WithFile(path), config.WithEnvPrefix("QUAYSECRET"),
		config.WithOverrides(map[string]any{"override": "override-credential"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.File.Value() != "yaml-credential" || cfg.Env.Value() != "env-credential" || cfg.Override.Value() != "override-credential" {
		t.Error("Load did not preserve the original text from each layer")
	}
}

func TestSecretRedactsFieldAndConfig(t *testing.T) {
	const plaintext = "sample-test-credential"
	cfg := struct {
		Token config.Secret `json:"token"`
	}{Token: plaintext}

	for _, tc := range []struct {
		name string
		data any
		json string
	}{
		{"field", cfg.Token, `"[REDACTED]"`},
		{"config", cfg, `{"token":"[REDACTED]"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := json.Marshal(tc.data)
			if err != nil || string(encoded) != tc.json {
				t.Errorf("json.Marshal = %s, %v", encoded, err)
			}
			check := func(t *testing.T, output string) {
				t.Helper()
				if strings.Contains(output, plaintext) || !strings.Contains(output, config.RedactedValue) {
					t.Errorf("expected redacted output, got %q", output)
				}
			}
			for _, verb := range []string{"%s", "%v", "%+v", "%#v"} {
				t.Run(verb, func(t *testing.T) {
					check(t, fmt.Sprintf(verb, tc.data))
				})
			}
			var buf bytes.Buffer
			for _, format := range []struct {
				name    string
				handler slog.Handler
			}{
				{"json", slog.NewJSONHandler(&buf, nil)},
				{"text", slog.NewTextHandler(&buf, nil)},
				{"console", log.NewConsoleHandler(&buf, nil)},
			} {
				t.Run(format.name, func(t *testing.T) {
					buf.Reset()
					slog.New(format.handler).InfoContext(t.Context(), "loaded", slog.Any("value", tc.data))
					check(t, buf.String())
				})
			}
		})
	}
}
