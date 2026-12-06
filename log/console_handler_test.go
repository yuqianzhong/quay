package log_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/slogtest"
	"time"

	"github.com/yuqianzhong/quay/log"
)

type secretValuer string

func (s secretValuer) LogValue() slog.Value {
	return slog.StringValue("redacted:" + string(s))
}

func TestConsoleHandlerColorAndNoColorRendering(t *testing.T) {
	fixedTime := time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)

	tests := []struct {
		name        string
		enableColor bool
		level       slog.Level
		wantLevel   string
	}{
		{"debug colored", true, slog.LevelDebug, "DEBUG"},
		{"info colored", true, slog.LevelInfo, "INFO "},
		{"warn colored", true, slog.LevelWarn, "WARN "},
		{"error colored", true, slog.LevelError, "ERROR"},
		{"info uncolored", false, slog.LevelInfo, "INFO "},
		{"error uncolored", false, slog.LevelError, "ERROR"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			h := log.NewConsoleHandler(&buf, &log.ConsoleHandlerOptions{
				Level:       slog.LevelDebug,
				EnableColor: tc.enableColor,
			})

			r := slog.NewRecord(fixedTime, tc.level, "server ready", 0)
			r.AddAttrs(
				slog.String("addr", ":8080"),
				slog.String("note", "hello world"),
				slog.String("empty", ""),
				slog.Any("err", errors.New("boom failed")),
				slog.Any("token", secretValuer("xyz")),
				slog.Group("http",
					slog.Int("status", 200),
					slog.String("path", "/v1/items"),
				),
			)

			if err := h.Handle(context.Background(), r); err != nil {
				t.Fatalf("Handle() failed: %v", err)
			}

			line := buf.String()
			if !strings.HasSuffix(line, "\n") {
				t.Fatalf("line missing trailing newline: %q", line)
			}
			trimmed := strings.TrimSuffix(line, "\n")
			if strings.Contains(trimmed, "\n") {
				t.Fatalf("console output must be single-line, got: %q", line)
			}

			hasANSI := strings.Contains(trimmed, "\x1b[")
			if tc.enableColor && !hasANSI {
				t.Errorf("expected ANSI escape sequence in colored output: %q", trimmed)
			}
			if !tc.enableColor && hasANSI {
				t.Errorf("unexpected ANSI escape sequence in uncolored output: %q", trimmed)
			}

			wantParts := []string{
				"2026-12-05T10:30:00Z",
				tc.wantLevel,
				"server ready",
				"addr=:8080",
				`note="hello world"`,
				`empty=""`,
				`err="boom failed"`,
				"token=redacted:xyz",
				"http.status=200",
				"http.path=/v1/items",
			}
			for _, want := range wantParts {
				if !strings.Contains(trimmed, want) {
					t.Errorf("output %q missing %q", trimmed, want)
				}
			}
		})
	}
}

func TestConsoleHandlerSourceAndReplaceAttr(t *testing.T) {
	var buf bytes.Buffer
	h := log.NewConsoleHandler(&buf, &log.ConsoleHandlerOptions{
		Level:     slog.LevelInfo,
		AddSource: true,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == "drop_me" {
				return slog.Attr{}
			}
			if len(groups) == 1 && groups[0] == "http" && a.Key == "secret" {
				return slog.String("secret", "***")
			}
			return a
		},
	})

	logger := slog.New(h)
	logger.With("drop_me", "gone").WithGroup("http").Info("with source", "secret", "raw")
	line := strings.TrimSpace(buf.String())

	if !strings.Contains(line, "console_handler_test.go:") {
		t.Errorf("expected source file:line in output, got: %q", line)
	}
	if strings.Contains(line, "drop_me") {
		t.Errorf("expected drop_me to be removed by ReplaceAttr, got: %q", line)
	}
	if !strings.Contains(line, "http.secret=***") {
		t.Errorf("expected http.secret=*** after ReplaceAttr, got: %q", line)
	}
}

func TestConsoleHandlerEmptyKeyInGroupPreservesDotSeparator(t *testing.T) {
	var buf bytes.Buffer
	h := log.NewConsoleHandler(&buf, &log.ConsoleHandlerOptions{
		Level:       slog.LevelInfo,
		EnableColor: false,
	})

	logger := slog.New(h).With("worker", "job-a").WithGroup("worker")
	logger.Info("processed", slog.String("", "done"))

	line := strings.TrimSpace(buf.String())
	if !strings.Contains(line, "worker=job-a") {
		t.Errorf("expected top-level worker=job-a, got: %q", line)
	}
	if !strings.Contains(line, "worker.=done") {
		t.Errorf("expected grouped empty key worker.=done, got: %q", line)
	}
}

func TestConsoleHandlerEscapesControlCharsInSourceAndMessage(t *testing.T) {
	var buf bytes.Buffer
	h := log.NewConsoleHandler(&buf, &log.ConsoleHandlerOptions{
		Level:       slog.LevelInfo,
		AddSource:   true,
		EnableColor: false,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.SourceKey {
				return slog.Any(slog.SourceKey, &slog.Source{File: "dir/bad\nfile.go", Line: 42})
			}
			return a
		},
	})

	logger := slog.New(h)
	logger.Info("line1\vline2\u2028line3")

	raw := buf.String()
	trimmed := strings.TrimSuffix(raw, "\n")
	if strings.ContainsAny(trimmed, "\r\n\v\f\u0085\u2028\u2029") {
		t.Fatalf("console output broke single-line invariant: %q", raw)
	}
	if !strings.Contains(trimmed, `"dir/bad\nfile.go:42"`) {
		t.Errorf("expected escaped source in output, got: %q", trimmed)
	}
	if !strings.Contains(trimmed, `"line1\vline2\u2028line3"`) {
		t.Errorf("expected escaped message in output, got: %q", trimmed)
	}
}

func TestConsoleHandlerConcurrentWritesNotInterleaved(t *testing.T) {
	var buf bytes.Buffer
	base := log.NewConsoleHandler(&buf, &log.ConsoleHandlerOptions{Level: slog.LevelInfo})

	const workers = 8
	const perWorker = 30

	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			logger := slog.New(base).With("worker", id)
			for j := range perWorker {
				logger.Info("concurrent message", "seq", j)
			}
		}(i)
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != workers*perWorker {
		t.Fatalf("got %d lines, want %d", len(lines), workers*perWorker)
	}
	for idx, line := range lines {
		if !strings.Contains(line, "INFO ") || !strings.Contains(line, "concurrent message") || !strings.Contains(line, "worker=") || !strings.Contains(line, "seq=") {
			t.Errorf("line %d appears malformed/interleaved: %q", idx, line)
		}
	}
}

func TestConsoleHandlerSlogtestCompliance(t *testing.T) {
	var buf bytes.Buffer
	h := log.NewConsoleHandler(&buf, &log.ConsoleHandlerOptions{
		Level:       slog.LevelInfo,
		EnableColor: false,
	})

	results := func() []map[string]any {
		var ms []map[string]any
		for rawLine := range strings.SplitSeq(strings.TrimSuffix(buf.String(), "\n"), "\n") {
			if rawLine == "" {
				continue
			}
			ms = append(ms, parseConsoleLineForSlogtest(t, rawLine))
		}
		return ms
	}

	if err := slogtest.TestHandler(h, results); err != nil {
		t.Fatalf("slogtest.TestHandler(ConsoleHandler) failed:\n%v\noutput:\n%s", err, buf.String())
	}
}

func parseConsoleLineForSlogtest(t *testing.T, line string) map[string]any {
	t.Helper()

	m := make(map[string]any)
	rest := strings.TrimSpace(line)

	if first, after, ok := cutToken(rest); ok {
		if _, err := time.Parse(time.RFC3339, first); err == nil {
			m[slog.TimeKey] = first
			rest = strings.TrimSpace(after)
		}
	}

	if lvl, after, ok := cutToken(rest); ok {
		m[slog.LevelKey] = lvl
		rest = strings.TrimSpace(after)
	}

	var msgParts []string
	inAttrs := false
	for rest != "" {
		tok, after, ok := nextConsoleToken(rest)
		if !ok {
			break
		}
		rest = strings.TrimSpace(after)

		k, v, hasEq := splitAttrToken(tok)
		if !hasEq && !inAttrs {
			msgParts = append(msgParts, tok)
			continue
		}
		inAttrs = true
		insertNestedAttr(m, k, v)
	}
	m[slog.MessageKey] = strings.Join(msgParts, " ")
	return m
}

func cutToken(s string) (tok, rest string, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", false
	}
	if i := strings.IndexByte(s, ' '); i >= 0 {
		return s[:i], s[i+1:], true
	}
	return s, "", true
}

func nextConsoleToken(s string) (tok, rest string, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", false
	}
	inQuote := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if c == ' ' && !inQuote {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", true
}

func splitAttrToken(tok string) (key, val string, ok bool) {
	inQuote := false
	escaped := false
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if c == '=' && !inQuote {
			rawKey := tok[:i]
			rawVal := tok[i+1:]
			if unq, err := strconv.Unquote(rawKey); err == nil {
				rawKey = unq
			}
			if unq, err := strconv.Unquote(rawVal); err == nil {
				rawVal = unq
			}
			return rawKey, rawVal, true
		}
	}
	return "", "", false
}

func insertNestedAttr(m map[string]any, dottedKey, val string) {
	parts := strings.Split(dottedKey, ".")
	cur := m
	for _, p := range parts[:len(parts)-1] {
		next, ok := cur[p].(map[string]any)
		if !ok {
			next = make(map[string]any)
			cur[p] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = val
}

func TestNewConsoleHandlerAutoDisablesColorOnNoColorAndFile(t *testing.T) {
	t.Run("disables color when NO_COLOR is non-empty", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		var buf bytes.Buffer
		logger := slog.New(log.NewConsoleHandler(&buf, &log.ConsoleHandlerOptions{
			EnableColor: true,
		}))
		logger.Info("hello")
		if strings.Contains(buf.String(), "\x1b[") {
			t.Fatalf("expected NO_COLOR to suppress ANSI codes, got %q", buf.String())
		}
	})

	t.Run("disables color when writing to a regular file", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		logPath := filepath.Join(t.TempDir(), "direct.log")
		f, err := os.Create(logPath)
		if err != nil {
			t.Fatalf("create file: %v", err)
		}
		defer f.Close()

		logger := slog.New(log.NewConsoleHandler(f, &log.ConsoleHandlerOptions{
			EnableColor: true,
		}))
		logger.Info("file message")
		if err := f.Close(); err != nil {
			t.Fatalf("close file: %v", err)
		}

		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read file: %v", err)
		}
		if strings.Contains(string(data), "\x1b[") {
			t.Fatalf("expected file writer to suppress ANSI codes, got %q", string(data))
		}
		if !strings.Contains(string(data), "file message") {
			t.Fatalf("expected log line in file, got %q", string(data))
		}
	})
}
