package log

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	ansiReset  = "\x1b[0m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
)

// ConsoleHandlerOptions 用于配置 NewConsoleHandler。
type ConsoleHandlerOptions struct {
	Level       slog.Leveler
	AddSource   bool
	ReplaceAttr func(groups []string, a slog.Attr) slog.Attr
	EnableColor bool
}

type consoleHandler struct {
	w    io.Writer
	mu   *sync.Mutex
	opts ConsoleHandlerOptions
	ops  []handlerOp
}

// NewConsoleHandler 返回零依赖的 slog.Handler，向 w 输出单行人工可读日志。
// 当环境变量 NO_COLOR 非空，或 w 为非 stdout/stderr 的文件时，自动禁用 ANSI 颜色。
func NewConsoleHandler(w io.Writer, opts *ConsoleHandlerOptions) slog.Handler {
	if w == nil {
		w = io.Discard
	}
	var cfg ConsoleHandlerOptions
	if opts != nil {
		cfg = *opts
	}
	if cfg.EnableColor && (os.Getenv("NO_COLOR") != "" || isNonStdFile(w)) {
		cfg.EnableColor = false
	}
	return &consoleHandler{
		w:    w,
		mu:   &sync.Mutex{},
		opts: cfg,
	}
}

func isNonStdFile(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && f != os.Stdout && f != os.Stderr
}

func (h *consoleHandler) Enabled(_ context.Context, level slog.Level) bool {
	minLevel := slog.LevelInfo
	if h.opts.Level != nil {
		minLevel = h.opts.Level.Level()
	}
	return level >= minLevel
}

func (h *consoleHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	cloned := slices.Clone(attrs)
	ops := append(slices.Clip(h.ops), handlerOp{attrs: cloned})

	return &consoleHandler{
		w:    h.w,
		mu:   h.mu,
		opts: h.opts,
		ops:  ops,
	}
}

func (h *consoleHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	ops := append(slices.Clip(h.ops), handlerOp{group: name})

	return &consoleHandler{
		w:    h.w,
		mu:   h.mu,
		opts: h.opts,
		ops:  ops,
	}
}

func (h *consoleHandler) Handle(_ context.Context, r slog.Record) error {
	var buf bytes.Buffer

	if !r.Time.IsZero() {
		if a, ok := h.resolveBuiltInAttr(slog.Time(slog.TimeKey, r.Time.Round(0))); ok {
			if a.Value.Kind() == slog.KindTime {
				buf.WriteString(a.Value.Time().Format(time.RFC3339))
			} else {
				writeConsoleValue(&buf, a.Value)
			}
		}
	}

	if a, ok := h.resolveBuiltInAttr(slog.Any(slog.LevelKey, r.Level)); ok {
		writeSpaceIfNeeded(&buf)
		var label string
		colorLevel := r.Level
		if lvl, ok := a.Value.Any().(slog.Level); ok {
			colorLevel = lvl
			label = fmt.Sprintf("%-5s", lvl.String())
		} else {
			label = fmt.Sprintf("%-5s", a.Value.String())
		}
		if h.opts.EnableColor {
			buf.WriteString(levelColor(colorLevel))
			buf.WriteString(label)
			buf.WriteString(ansiReset)
		} else {
			buf.WriteString(label)
		}
	}

	if h.opts.AddSource && r.PC != 0 {
		if src := r.Source(); src != nil {
			if a, ok := h.resolveBuiltInAttr(slog.Any(slog.SourceKey, src)); ok {
				writeSpaceIfNeeded(&buf)
				if s, ok := a.Value.Any().(*slog.Source); ok && s != nil {
					writeConsoleString(&buf, fmt.Sprintf("%s:%d", s.File, s.Line))
				} else {
					writeConsoleValue(&buf, a.Value)
				}
			}
		}
	}

	if a, ok := h.resolveBuiltInAttr(slog.String(slog.MessageKey, r.Message)); ok {
		msg := a.Value.String()
		if msg != "" {
			writeSpaceIfNeeded(&buf)
			if strings.IndexFunc(msg, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
				buf.WriteString(strconv.Quote(msg))
			} else {
				buf.WriteString(msg)
			}
		}
	}

	var groups []string
	for _, op := range h.ops {
		if op.group != "" {
			groups = append(groups, op.group)
			continue
		}
		for _, a := range op.attrs {
			appendConsoleAttr(&buf, groups, a, h.opts.ReplaceAttr)
		}
	}
	r.Attrs(func(a slog.Attr) bool {
		appendConsoleAttr(&buf, groups, a, h.opts.ReplaceAttr)
		return true
	})

	buf.WriteByte('\n')

	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.w.Write(buf.Bytes())
	return err
}

func (h *consoleHandler) resolveBuiltInAttr(a slog.Attr) (slog.Attr, bool) {
	if h.opts.ReplaceAttr != nil {
		a = h.opts.ReplaceAttr(nil, a)
	}
	a.Value = a.Value.Resolve()
	return a, !a.Equal(slog.Attr{})
}

func appendConsoleGroup(buf *bytes.Buffer, groups []string, a slog.Attr, replaceAttr func([]string, slog.Attr) slog.Attr) {
	attrs := a.Value.Group()
	if len(attrs) == 0 {
		return
	}
	nextGroups := groups
	if a.Key != "" {
		nextGroups = append(slices.Clip(groups), a.Key)
	}
	for _, ga := range attrs {
		appendConsoleAttr(buf, nextGroups, ga, replaceAttr)
	}
}

func appendConsoleAttr(buf *bytes.Buffer, groups []string, a slog.Attr, replaceAttr func([]string, slog.Attr) slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		appendConsoleGroup(buf, groups, a, replaceAttr)
		return
	}

	if replaceAttr != nil {
		a = replaceAttr(groups, a)
		a.Value = a.Value.Resolve()
		if a.Equal(slog.Attr{}) {
			return
		}
		if a.Value.Kind() == slog.KindGroup {
			appendConsoleGroup(buf, groups, a, replaceAttr)
			return
		}
	}

	writeSpaceIfNeeded(buf)
	writeConsoleString(buf, joinGroupKey(groups, a.Key))
	buf.WriteByte('=')
	writeConsoleValue(buf, a.Value)
}

func joinGroupKey(groups []string, key string) string {
	if len(groups) == 0 {
		return key
	}
	return strings.Join(groups, ".") + "." + key
}

func writeSpaceIfNeeded(buf *bytes.Buffer) {
	if buf.Len() > 0 {
		buf.WriteByte(' ')
	}
}

func writeConsoleValue(buf *bytes.Buffer, v slog.Value) {
	switch v.Kind() {
	case slog.KindString:
		writeConsoleString(buf, v.String())
	case slog.KindInt64:
		buf.WriteString(strconv.FormatInt(v.Int64(), 10))
	case slog.KindUint64:
		buf.WriteString(strconv.FormatUint(v.Uint64(), 10))
	case slog.KindFloat64:
		buf.WriteString(strconv.FormatFloat(v.Float64(), 'g', -1, 64))
	case slog.KindBool:
		buf.WriteString(strconv.FormatBool(v.Bool()))
	case slog.KindDuration:
		buf.WriteString(v.Duration().String())
	case slog.KindTime:
		buf.WriteString(v.Time().Format(time.RFC3339Nano))
	default:
		writeConsoleString(buf, fmt.Sprint(v.Any()))
	}
}

func writeConsoleString(buf *bytes.Buffer, s string) {
	if needsQuoting(s) {
		buf.WriteString(strconv.Quote(s))
		return
	}
	buf.WriteString(s)
}

func needsQuoting(s string) bool {
	if len(s) == 0 {
		return true
	}
	for _, r := range s {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) || r == '"' || r == '=' || r == '\\' {
			return true
		}
	}
	return false
}

func levelColor(level slog.Level) string {
	switch {
	case level < slog.LevelInfo:
		return ansiCyan
	case level < slog.LevelWarn:
		return ansiGreen
	case level < slog.LevelError:
		return ansiYellow
	default:
		return ansiRed
	}
}
