package config_test

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"

	"github.com/yuqianzhong/quay/config"
)

func writeYAML(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadMergesFilesAndOverridesInOrder(t *testing.T) {
	cfg := struct {
		Name   string `koanf:"name"`
		Port   int    `koanf:"port"`
		Debug  bool   `koanf:"debug"`
		Region string `koanf:"region"`
	}{Name: "default", Port: 80, Debug: true, Region: "west"}
	err := config.Load(&cfg,
		config.WithFile(writeYAML(t, "name: base\nport: 0\n")),
		config.WithOverrides(map[string]any{"name": "override", "debug": false}),
		config.WithFile(writeYAML(t, "name: ''\n")),
	)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "" || cfg.Port != 0 || cfg.Debug || cfg.Region != "west" {
		t.Errorf("unexpected merged config: %+v", cfg)
	}
}

func TestLoadChecksTargetBeforeLoading(t *testing.T) {
	var pointer *struct{}
	for _, dst := range []any{nil, pointer, struct{}{}, new(int), &pointer} {
		err := config.Load(dst, config.WithFile("absent.yaml"))
		if err == nil || !strings.Contains(err.Error(), "struct") || !strings.Contains(err.Error(), "pointer") {
			t.Errorf("Load(%T) = %v, want a target error", dst, err)
		}
	}
}

func TestLoadChecksUnknownKeysAfterMerging(t *testing.T) {
	var cfg struct {
		Port int `koanf:"port"`
	}
	file := config.WithFile(writeYAML(t, "port:\n  naem: old\n"))
	if err := config.Load(&cfg, file); err == nil {
		t.Fatal("Load accepted the invalid port subtree")
	}
	err := config.Load(&cfg, file, config.WithOverrides(map[string]any{"port": 80}))
	if err != nil || cfg.Port != 80 {
		t.Fatalf("Load after replacing the port subtree: port = %d, err = %v", cfg.Port, err)
	}
}

func TestWithEnvMapsOnlyPrefixedNestedAndSnakeCaseKeys(t *testing.T) {
	t.Setenv("QUAYCFG_HTTP__READ_HEADER_TIMEOUT", "12s")
	t.Setenv("QUAYCFGX_OTHER", "ignored")
	for _, prefix := range []string{"QUAYCFG", "QUAYCFG_", "QUAYCFG___"} {
		var cfg struct {
			HTTP struct {
				ReadHeaderTimeout string `koanf:"read_header_timeout"`
			} `koanf:"http"`
		}
		err := config.Load(&cfg, config.WithEnv(prefix))
		if err != nil || cfg.HTTP.ReadHeaderTimeout != "12s" {
			t.Errorf("Load with prefix %q: timeout = %q, err = %v", prefix, cfg.HTTP.ReadHeaderTimeout, err)
		}
	}
	for _, prefix := range []string{"", " \t", "___", " _ _\t_ "} {
		err := config.Load(&struct{}{}, config.WithEnv(prefix))
		if err == nil || !strings.Contains(err.Error(), "prefix") {
			t.Errorf("Load with prefix %q = %v, want prefix error", prefix, err)
		}
	}
}

func TestWithProviderLoadsDataAndPreservesSourceErrors(t *testing.T) {
	var cfg struct {
		Name string `koanf:"name"`
	}
	source := file.Provider(writeYAML(t, "name: native\n"))
	err := config.Load(&cfg,
		config.WithProvider(source, yaml.Parser()),
		config.WithFile(""), config.WithOverrides(nil), config.WithOverrides(map[string]any{}),
	)
	if err != nil || cfg.Name != "native" {
		t.Fatalf("Load with file Provider and YAML Parser: name = %q, err = %v", cfg.Name, err)
	}
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	err = config.Load(&cfg, config.WithProvider(file.Provider(missing), yaml.Parser()))
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "provider") {
		t.Errorf("missing provider input: %v", err)
	}
	invalid := sharedMap{err: errors.New("invalid input")}
	for _, opt := range []config.Option{config.WithProvider(invalid, nil), config.WithProvider(source, invalid)} {
		if err := config.Load(&cfg, opt); !errors.Is(err, invalid.err) || !strings.Contains(err.Error(), "provider") {
			t.Errorf("missing source error or provider context: %v", err)
		}
	}
	for _, provider := range []koanf.Provider{nil, (*confmap.Confmap)(nil)} {
		err := config.Load(&cfg, config.WithProvider(provider, nil))
		if err == nil || !strings.Contains(err.Error(), "nil provider") {
			t.Errorf("Load with nil provider: %v", err)
		}
	}
}

func TestLoadReusingOptionKeepsNestedMappingsIndependent(t *testing.T) {
	for _, tc := range []struct {
		name string
		base config.Option
	}{
		{"overrides", config.WithOverrides(map[string]any{"server.port": 80})},
		{"provider", config.WithProvider(confmap.Provider(map[string]any{"server.port": 80}, "."), nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type cfg struct {
				Server map[string]int `koanf:"server"`
			}
			var first, second cfg
			err := config.Load(&first, tc.base, config.WithOverrides(map[string]any{"server": map[string]any{"port": 443}}))
			if err != nil || first.Server["port"] != 443 {
				t.Fatalf("overridden server = %v, err = %v", first.Server, err)
			}
			if err := config.Load(&second, tc.base); err != nil || second.Server["port"] != 80 {
				t.Fatalf("base server after override = %v, err = %v", second.Server, err)
			}
		})
	}
}

func TestLoadLayerPermutations(t *testing.T) {
	t.Setenv("QUAYORDER_NAME", "env")
	layers := []struct {
		name   string
		option config.Option
	}{
		{"file", config.WithFile(writeYAML(t, "name: file\n"))},
		{"env", config.WithEnv("QUAYORDER")},
		{"override", config.WithOverrides(map[string]any{"name": "override"})},
		{"provider", config.WithProvider(confmap.Provider(map[string]any{"name": "provider"}, "."), nil)},
	}
	var permute func(int)
	permute = func(start int) {
		if start < len(layers) {
			for i := start; i < len(layers); i++ {
				layers[start], layers[i] = layers[i], layers[start]
				permute(start + 1)
				layers[start], layers[i] = layers[i], layers[start]
			}
			return
		}
		var opts []config.Option
		var names []string
		for _, layer := range layers {
			opts = append(opts, layer.option)
			names = append(names, layer.name)
		}
		t.Run(strings.Join(names, "_"), func(t *testing.T) {
			var cfg struct {
				Name string `koanf:"name"`
			}
			if err := config.Load(&cfg, opts...); err != nil || cfg.Name != names[len(names)-1] {
				t.Fatalf("Load(%v): name = %q, err = %v", names, cfg.Name, err)
			}
		})
	}
	permute(0)
}

type sharedMap struct {
	data map[string]any
	err  error
}

func (m sharedMap) Read() (map[string]any, error) {
	return m.data, m.err
}

func (sharedMap) ReadBytes() ([]byte, error) {
	return nil, errors.New("shared map does not provide bytes")
}

func (m sharedMap) Unmarshal([]byte) (map[string]any, error) {
	return m.data, m.err
}

func (sharedMap) Marshal(map[string]any) ([]byte, error) {
	return nil, errors.New("shared map does not marshal data")
}

func TestLoadConcurrentlyWithSharedOptions(t *testing.T) {
	bytesProvider := file.Provider(writeYAML(t, ""))
	for _, tc := range []struct {
		name string
		opt  func(sharedMap) config.Option
	}{
		{"provider", func(m sharedMap) config.Option { return config.WithProvider(m, nil) }},
		{"parser", func(m sharedMap) config.Option { return config.WithProvider(bytesProvider, m) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := map[string]any{"values": map[any]any{"port": uint16(3)}}
			provider := tc.opt(sharedMap{data: data})
			override := config.WithOverrides(map[string]any{"values.workers": 3})
			t.Cleanup(func() {
				if values, ok := data["values"].(map[any]any); !ok || values["port"] != uint16(3) || len(values) != 1 {
					t.Errorf("Load modified its input: %v", data)
				}
			})
			for i := 1; i <= 16; i++ {
				t.Run(strconv.Itoa(i), func(t *testing.T) {
					t.Parallel()
					var cfg struct {
						Values map[string]any `koanf:"values"`
					}
					err := config.Load(&cfg, provider, override, config.WithOverrides(map[string]any{"values.index": i}))
					if err != nil || cfg.Values["index"] != i || cfg.Values["port"] != uint16(3) || cfg.Values["workers"] != 3 {
						t.Errorf("Load: values = %v, err = %v", cfg.Values, err)
					}
				})
			}
		})
	}
}

func TestLoadFileErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	err := config.Load(&struct{}{}, config.WithFile(missing))
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), missing) {
		t.Errorf("missing file error = %v", err)
	}
	malformed := writeYAML(t, "invalid: [\n")
	err = config.Load(&struct{}{}, config.WithFile(malformed))
	if err == nil || !strings.Contains(err.Error(), malformed) {
		t.Errorf("malformed file error = %v", err)
	}
}

func TestLoadDecodesEnvironmentStrings(t *testing.T) {
	t.Setenv("QUAYDECODE_COUNT", "12")
	t.Setenv("QUAYDECODE_RATIO", "1.25")
	t.Setenv("QUAYDECODE_ENABLED", "true")
	t.Setenv("QUAYDECODE_TIMEOUT", "250ms")
	t.Setenv("QUAYDECODE_NAMES", "alice,bob")
	t.Setenv("QUAYDECODE_ADDR", "2001:db8::1")
	var cfg struct {
		Count   int           `koanf:"count"`
		Ratio   float64       `koanf:"ratio"`
		Enabled bool          `koanf:"enabled"`
		Timeout time.Duration `koanf:"timeout"`
		Names   []string      `koanf:"names"`
		Addr    netip.Addr    `koanf:"addr"`
	}
	err := config.Load(&cfg, config.WithEnv("QUAYDECODE"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Count != 12 || cfg.Ratio != 1.25 || !cfg.Enabled || cfg.Timeout != 250*time.Millisecond ||
		!slices.Equal(cfg.Names, []string{"alice", "bob"}) || cfg.Addr != netip.MustParseAddr("2001:db8::1") {
		t.Errorf("unexpected decoded config: %+v", cfg)
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	t.Setenv("QUAYUNKNOWN_HTTP__TIEMOUT", "5s")
	for _, tc := range []struct {
		name string
		opt  config.Option
	}{
		{"file", config.WithFile(writeYAML(t, "http:\n  tiemout: 5s\n"))},
		{"env", config.WithEnv("QUAYUNKNOWN")},
		{"override", config.WithOverrides(map[string]any{"http.tiemout": "5s"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg struct {
				HTTP struct {
					Timeout time.Duration `koanf:"timeout"`
				} `koanf:"http"`
			}
			err := config.Load(&cfg, tc.opt)
			if err == nil || !strings.Contains(err.Error(), "decode") || !strings.Contains(err.Error(), "tiemout") {
				t.Errorf("unknown key error = %v", err)
			}
		})
	}
}

func TestLoadRejectsNestedKeysUnderScalarFields(t *testing.T) {
	t.Setenv("QUAYCONFLICT_PORT", "80")
	t.Setenv("QUAYCONFLICT_PORT__NAME", "sample")
	for _, tc := range []struct {
		name string
		opt  config.Option
	}{
		{"env", config.WithEnv("QUAYCONFLICT")},
		{"overrides", config.WithOverrides(map[string]any{"port": 80, "port.name": "sample"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg struct {
				Port int    `koanf:"port"`
				Name string `koanf:"name"`
			}
			if err := config.Load(&cfg, tc.opt); err == nil || !strings.Contains(err.Error(), "port") {
				t.Fatalf("Load returned %v for nested key under port", err)
			}
			if cfg.Name != "" {
				t.Errorf("port.name populated sibling name with %q", cfg.Name)
			}
		})
	}
}

type childConfig struct {
	Value int `koanf:"value"`
	calls int
}

func (c *childConfig) Validate() error {
	c.calls++
	return nil
}

type validatedConfig struct {
	Child childConfig `koanf:"child"`
	calls int
	err   error
}

func (c *validatedConfig) Validate() error {
	c.calls++
	return c.err
}

func TestLoadValidatesOnlyTheDecodedRoot(t *testing.T) {
	rejected := errors.New("invalid capacity")
	cfg := validatedConfig{err: rejected}
	err := config.Load(&cfg, config.WithOverrides(map[string]any{"child.value": "5"}))
	if cfg.Child.Value != 5 || cfg.calls != 1 || cfg.Child.calls != 0 {
		t.Fatalf("unexpected validation of decoded configuration: %+v", cfg)
	}
	if !errors.Is(err, rejected) || !strings.Contains(err.Error(), "validate") {
		t.Errorf("root validation error = %v", err)
	}
	cfg.calls = 0
	err = config.Load(&cfg, config.WithOverrides(map[string]any{"child.value": "invalid"}))
	if err == nil || !strings.Contains(err.Error(), "decode") || errors.Unwrap(err) == nil || cfg.calls != 0 {
		t.Errorf("decode failure: err = %v, validation calls = %d", err, cfg.calls)
	}
}
