package log_test

import (
	"encoding/json/v2"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yuqianzhong/quay/log"
)

func TestNewOptionsDefaults(t *testing.T) {
	opts := log.NewOptions()
	if opts == nil {
		t.Fatal("NewOptions() returned nil")
	}
	if opts.Service != "" {
		t.Errorf("Service = %q, want empty", opts.Service)
	}
	if opts.Level != "info" {
		t.Errorf("Level = %q, want %q", opts.Level, "info")
	}
	if opts.Format != "json" {
		t.Errorf("Format = %q, want %q", opts.Format, "json")
	}
	if opts.AddSource {
		t.Error("AddSource = true, want false")
	}
	if opts.FullSource {
		t.Error("FullSource = true, want false")
	}
	if opts.EnableColor {
		t.Error("EnableColor = true, want false")
	}
	if !slices.Equal(opts.OutputPaths, []string{"stdout"}) {
		t.Errorf("OutputPaths = %v, want [stdout]", opts.OutputPaths)
	}
	if opts.LevelVar != nil {
		t.Errorf("LevelVar = %v, want nil", opts.LevelVar)
	}
}

func TestOptionsJSONAndKoanfTags(t *testing.T) {
	wantTags := map[string]struct {
		json  string
		koanf string
	}{
		"Service":     {json: "service", koanf: "service"},
		"Level":       {json: "level", koanf: "level"},
		"Format":      {json: "format", koanf: "format"},
		"AddSource":   {json: "add_source", koanf: "add_source"},
		"FullSource":  {json: "full_source", koanf: "full_source"},
		"EnableColor": {json: "enable_color", koanf: "enable_color"},
		"OutputPaths": {json: "output_paths", koanf: "output_paths"},
		"LevelVar":    {json: "-", koanf: "-"},
	}

	typ := reflect.TypeFor[log.Options]()
	if typ.NumField() != len(wantTags) {
		t.Fatalf("Options has %d fields, want %d", typ.NumField(), len(wantTags))
	}
	for f := range typ.Fields() {
		want, ok := wantTags[f.Name]
		if !ok {
			t.Errorf("unexpected field %q on Options", f.Name)
			continue
		}
		if got := f.Tag.Get("json"); got != want.json {
			t.Errorf("Options.%s json tag = %q, want %q", f.Name, got, want.json)
		}
		if got := f.Tag.Get("koanf"); got != want.koanf {
			t.Errorf("Options.%s koanf tag = %q, want %q", f.Name, got, want.koanf)
		}
	}
}

func TestOptionsEmbeddedInAppConfigJSONSerialization(t *testing.T) {
	type appConfig struct {
		Log log.Options `json:"log" koanf:"log"`
	}

	raw := `{
		"log": {
			"service": "billing-api",
			"level": "debug",
			"format": "text",
			"add_source": true,
			"full_source": true,
			"enable_color": true,
			"output_paths": ["stdout", "/tmp/app.log"]
		}
	}`

	var cfg appConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	opts := cfg.Log
	if opts.Service != "billing-api" ||
		opts.Level != "debug" ||
		opts.Format != "text" ||
		!opts.AddSource ||
		!opts.FullSource ||
		!opts.EnableColor ||
		!slices.Equal(opts.OutputPaths, []string{"stdout", "/tmp/app.log"}) {
		t.Fatalf("unmarshaled embedded Options mismatch: %+v", opts)
	}

	lv := new(slog.LevelVar)
	lv.Set(slog.LevelDebug)
	opts.LevelVar = lv
	data, err := json.Marshal(&opts)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if strings.Contains(string(data), "LevelVar") {
		t.Errorf("marshaled JSON unexpectedly includes LevelVar: %s", string(data))
	}
}

func TestOptionsValidate(t *testing.T) {
	tests := []struct {
		name      string
		opts      *log.Options
		wantErr   bool
		errSubstr []string
	}{
		{
			name:    "nil options uses defaults",
			opts:    nil,
			wantErr: false,
		},
		{
			name:    "zero value options uses defaults",
			opts:    &log.Options{},
			wantErr: false,
		},
		{
			name:    "default options are valid",
			opts:    log.NewOptions(),
			wantErr: false,
		},
		{
			name:    "case-insensitive levels and formats",
			opts:    &log.Options{Level: "DEBUG", Format: "TEXT", OutputPaths: []string{"stderr"}},
			wantErr: false,
		},
		{
			name:    "warn and error levels with json format",
			opts:    &log.Options{Level: "Warn", Format: "JSON"},
			wantErr: false,
		},
		{
			name:    "error level",
			opts:    &log.Options{Level: "ERROR", Format: "json"},
			wantErr: false,
		},
		{
			name:    "console output format case-insensitive",
			opts:    &log.Options{Level: "info", Format: "CONSOLE"},
			wantErr: false,
		},
		{
			name:      "invalid level rejected",
			opts:      &log.Options{Level: "fatal"},
			wantErr:   true,
			errSubstr: []string{"fatal"},
		},
		{
			name:      "invalid output format rejected",
			opts:      &log.Options{Format: "yaml"},
			wantErr:   true,
			errSubstr: []string{"yaml"},
		},
		{
			name:      "empty path entry in output paths rejected",
			opts:      &log.Options{OutputPaths: []string{"stdout", ""}},
			wantErr:   true,
			errSubstr: []string{"output"},
		},
		{
			name:      "whitespace-only path entry in output paths rejected",
			opts:      &log.Options{OutputPaths: []string{"   "}},
			wantErr:   true,
			errSubstr: []string{"output"},
		},
		{
			name:      "multiple validation errors aggregated",
			opts:      &log.Options{Level: "panic", Format: "xml"},
			wantErr:   true,
			errSubstr: []string{"panic", "xml"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.opts.Validate()
			if tc.wantErr {
				if err == nil {
					t.Fatal("Validate() = nil, want error")
				}
				for _, sub := range tc.errSubstr {
					if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(sub)) {
						t.Errorf("Validate() error = %q, want substring %q", err.Error(), sub)
					}
				}
				return
			}
			if err != nil {
				t.Errorf("Validate() = %v, want nil", err)
			}
		})
	}
}
