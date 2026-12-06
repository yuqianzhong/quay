package log

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sync"
	"sync/atomic"
)

var (
	initMu      sync.Mutex
	globalLevel atomic.Pointer[slog.LevelVar]
)

func init() {
	lv := new(slog.LevelVar)
	lv.Set(slog.LevelInfo)
	globalLevel.Store(lv)
}

type outputTarget struct {
	writer io.Writer
	isStd  bool
}

func noopCleanup() error { return nil }

// Init 根据 opts 构建日志记录器，将其设为进程全局的 slog.Default()
// （同时桥接标准库 log 包），并将 SetLevel/Level 绑定到其 LevelVar。
func Init(opts *Options) (func() error, error) {
	h, lv, cleanup, err := buildHandler(opts)
	if err != nil {
		return cleanup, err
	}
	initMu.Lock()
	globalLevel.Store(lv)
	slog.SetDefault(slog.New(h))
	initMu.Unlock()
	return cleanup, nil
}

// SetLevel 动态更新当前全局日志记录器的日志级别。
func SetLevel(level slog.Level) {
	globalLevel.Load().Set(level)
}

// Level 返回当前全局日志记录器的日志级别。
// 在调用 Init 之前，默认为 slog.LevelInfo。
func Level() slog.Level {
	return globalLevel.Load().Level()
}

// NewHandler 根据 opts 构建 slog.Handler，并返回幂等的清理函数，
// 用于关闭本包打开的所有日志文件（不会关闭 stdout/stderr）。
func NewHandler(opts *Options) (slog.Handler, func() error, error) {
	h, _, cleanup, err := buildHandler(opts)
	return h, cleanup, err
}

// New 根据 opts 构建独立的 *slog.Logger，并返回幂等的清理函数。
func New(opts *Options) (*slog.Logger, func() error, error) {
	h, _, cleanup, err := buildHandler(opts)
	if err != nil {
		return nil, cleanup, err
	}
	return slog.New(h), cleanup, nil
}

func buildHandler(opts *Options) (slog.Handler, *slog.LevelVar, func() error, error) {
	cfg, parsedLevel, hasLevel, format, err := resolveOptions(opts)
	if err != nil {
		return nil, nil, noopCleanup, err
	}

	paths := cfg.OutputPaths
	if len(paths) == 0 {
		paths = []string{"stdout"}
	}

	targets, cleanup, err := openOutputTargets(paths)
	if err != nil {
		return nil, nil, noopCleanup, err
	}

	lv := applyLevelVar(cfg.LevelVar, parsedLevel, hasLevel)

	var replaceAttr func([]string, slog.Attr) slog.Attr
	if cfg.AddSource && !cfg.FullSource {
		replaceAttr = shortSourceReplaceAttr
	}

	handlers := make([]slog.Handler, 0, len(targets))
	for _, target := range targets {
		var h slog.Handler
		switch format {
		case formatJSON:
			h = slog.NewJSONHandler(target.writer, &slog.HandlerOptions{
				AddSource:   cfg.AddSource,
				Level:       lv,
				ReplaceAttr: replaceAttr,
			})
		case formatText:
			h = slog.NewTextHandler(target.writer, &slog.HandlerOptions{
				AddSource:   cfg.AddSource,
				Level:       lv,
				ReplaceAttr: replaceAttr,
			})
		case formatConsole:
			h = NewConsoleHandler(target.writer, &ConsoleHandlerOptions{
				AddSource:   cfg.AddSource,
				Level:       lv,
				ReplaceAttr: replaceAttr,
				EnableColor: cfg.EnableColor && target.isStd,
			})
		}
		handlers = append(handlers, h)
	}

	var root slog.Handler
	if len(handlers) == 1 {
		root = handlers[0]
	} else {
		root = slog.NewMultiHandler(handlers...)
	}

	if cfg.Service != "" {
		root = root.WithAttrs([]slog.Attr{slog.String("service", cfg.Service)})
	}

	return NewContextHandler(root), lv, cleanup, nil
}

func applyLevelVar(existing *slog.LevelVar, lvl slog.Level, hasLevel bool) *slog.LevelVar {
	if existing != nil {
		if hasLevel {
			existing.Set(lvl)
		}
		return existing
	}

	lv := new(slog.LevelVar)
	if hasLevel {
		lv.Set(lvl)
	} else {
		lv.Set(slog.LevelInfo)
	}
	return lv
}

func openOutputTargets(paths []string) ([]outputTarget, func() error, error) {
	targets := make([]outputTarget, 0, len(paths))
	var openedFiles []*os.File

	closeAll := func() error {
		var errs []error
		for _, f := range openedFiles {
			if err := f.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}

	for _, p := range paths {
		switch p {
		case "stdout":
			targets = append(targets, outputTarget{writer: os.Stdout, isStd: true})
		case "stderr":
			targets = append(targets, outputTarget{writer: os.Stderr, isStd: true})
		default:
			dir := filepath.Dir(p)
			if dir != "" && dir != "." {
				if err := os.MkdirAll(dir, 0o750); err != nil {
					_ = closeAll()
					return nil, nil, fmt.Errorf("create log directory %q: %w", dir, err)
				}
			}
			f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				_ = closeAll()
				return nil, nil, fmt.Errorf("open log file %q: %w", p, err)
			}
			openedFiles = append(openedFiles, f)
			targets = append(targets, outputTarget{writer: f})
		}
	}

	var once sync.Once
	cleanup := func() error {
		var closeErr error
		once.Do(func() {
			closeErr = closeAll()
		})
		return closeErr
	}

	return targets, cleanup, nil
}

func shortSourceReplaceAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) != 0 || a.Key != slog.SourceKey {
		return a
	}
	src, ok := a.Value.Any().(*slog.Source)
	if !ok || src == nil {
		return a
	}
	if src.File == "" && src.Line == 0 {
		return slog.Attr{}
	}
	return slog.String(slog.SourceKey, formatShortSource(src.File, src.Line))
}

func formatShortSource(file string, line int) string {
	slashed := filepath.ToSlash(file)
	base := path.Base(slashed)
	dir := path.Base(path.Dir(slashed))
	if dir == "." || dir == "/" || dir == "" {
		return fmt.Sprintf("%s:%d", base, line)
	}
	return fmt.Sprintf("%s/%s:%d", dir, base, line)
}
