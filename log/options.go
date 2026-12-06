package log

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

type outputFormat string

const (
	defaultLevel  = "info"
	defaultFormat = formatJSON

	formatJSON    outputFormat = "json"
	formatText    outputFormat = "text"
	formatConsole outputFormat = "console"
)

// Options 定义用于构建 slog.Handler 或 slog.Logger 的配置项。
// 同时携带 json 与 koanf 结构体标签，可直接嵌入应用配置结构体中。
type Options struct {
	Service     string         `json:"service"      koanf:"service"`
	Level       string         `json:"level"        koanf:"level"`
	Format      string         `json:"format"       koanf:"format"`
	AddSource   bool           `json:"add_source"   koanf:"add_source"`
	FullSource  bool           `json:"full_source"  koanf:"full_source"`
	EnableColor bool           `json:"enable_color" koanf:"enable_color"`
	OutputPaths []string       `json:"output_paths" koanf:"output_paths"`
	LevelVar    *slog.LevelVar `json:"-"            koanf:"-"`
}

// NewOptions 返回带有生产安全默认值的 Options。
func NewOptions() *Options {
	return &Options{
		Level:       defaultLevel,
		Format:      string(defaultFormat),
		OutputPaths: []string{"stdout"},
	}
}

// Validate 校验已配置的日志级别（Level）、输出格式（Format）与输出路径（OutputPaths）。
// Level、Format 或 OutputPaths 为空时视为合法，并回退至默认值。
func (o *Options) Validate() error {
	_, _, _, _, err := resolveOptions(o)
	return err
}

func resolveOptions(o *Options) (cfg Options, lvl slog.Level, hasLevel bool, format outputFormat, err error) {
	format = defaultFormat
	if o == nil {
		return cfg, lvl, false, format, nil
	}
	cfg = *o

	var errs []error

	if cfg.Level != "" {
		parsed, parseErr := parseLevel(cfg.Level)
		if parseErr != nil {
			errs = append(errs, parseErr)
		} else {
			lvl = parsed
			hasLevel = true
		}
	}

	if cfg.Format != "" {
		parsed, parseErr := parseFormat(cfg.Format)
		if parseErr != nil {
			errs = append(errs, parseErr)
		} else {
			format = parsed
		}
	}

	for i, p := range cfg.OutputPaths {
		if strings.TrimSpace(p) == "" {
			errs = append(errs, fmt.Errorf("invalid output path at index %d: empty path", i))
		}
	}

	return cfg, lvl, hasLevel, format, errors.Join(errs...)
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level: %q (want debug, info, warn, or error)", s)
	}
}

func parseFormat(s string) (outputFormat, error) {
	switch strings.ToLower(s) {
	case string(formatJSON):
		return formatJSON, nil
	case string(formatText):
		return formatText, nil
	case string(formatConsole):
		return formatConsole, nil
	default:
		return "", fmt.Errorf("invalid output format: %q (want json, text, or console)", s)
	}
}
