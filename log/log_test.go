package log_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	stdlog "log"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yuqianzhong/quay/log"
)

func TestNewJSONOutputAndService(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "nested", "dir", "app.log")

	logger, cleanup, err := log.New(&log.Options{
		Service:     "order-service",
		Level:       "debug",
		Format:      "json",
		OutputPaths: []string{logPath},
	})
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	if cleanup == nil {
		t.Fatal("cleanup is nil")
	}

	logger.WithGroup("order").Debug("order created", "order_id", "ord-1")
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() failed: %v", err)
	}
	closedRec := slog.NewRecord(time.Now(), slog.LevelInfo, "after close", 0)
	if err := logger.Handler().Handle(context.Background(), closedRec); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Handle() after cleanup() = %v, want os.ErrClosed", err)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("second cleanup() failed: %v", err)
	}

	logger2, cleanup2, err := log.New(&log.Options{
		OutputPaths: []string{logPath},
	})
	if err != nil {
		t.Fatalf("second New() failed: %v", err)
	}
	logger2.Info("second entry")
	if err := cleanup2(); err != nil {
		t.Fatalf("cleanup2() failed: %v", err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2:\n%s", len(lines), string(data))
	}

	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("unmarshal first line: %v", err)
	}
	if _, err := time.Parse(time.RFC3339, first["time"].(string)); err != nil {
		t.Errorf("time %q is not valid RFC3339: %v", first["time"], err)
	}
	if first["level"] != "DEBUG" {
		t.Errorf("level = %v, want DEBUG", first["level"])
	}
	if first["msg"] != "order created" {
		t.Errorf("msg = %v, want %q", first["msg"], "order created")
	}
	if first["service"] != "order-service" {
		t.Errorf("service = %v, want %q", first["service"], "order-service")
	}
	orderGroup, ok := first["order"].(map[string]any)
	if !ok || orderGroup["order_id"] != "ord-1" {
		t.Errorf("order group = %v, want {order_id: ord-1}", first["order"])
	}
	if _, hasSource := first["source"]; hasSource {
		t.Errorf("unexpected source field when AddSource is false: %v", first["source"])
	}

	var second map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("unmarshal second line: %v", err)
	}
	if _, hasService := second["service"]; hasService {
		t.Errorf("unexpected service field when Service is empty: %v", second["service"])
	}
	if second["level"] != "INFO" {
		t.Errorf("second level = %v, want INFO", second["level"])
	}
	if second["msg"] != "second entry" {
		t.Errorf("second msg = %v, want %q", second["msg"], "second entry")
	}
}

func TestNewTextOutputFormat(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "text.log")

	logger, cleanup, err := log.New(&log.Options{
		Service:     "auth-api",
		Format:      "text",
		OutputPaths: []string{logPath},
	})
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	logger.Info("user logged in", "uid", "u-42")
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() failed: %v", err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	line := strings.TrimSpace(string(data))
	for _, want := range []string{"time=", "level=INFO", `msg="user logged in"`, "service=auth-api", "uid=u-42"} {
		if !strings.Contains(line, want) {
			t.Errorf("text output %q missing %q", line, want)
		}
	}
}

func TestSourceShortAndFull(t *testing.T) {
	dir := t.TempDir()
	shortPath := filepath.Join(dir, "short.log")
	fullPath := filepath.Join(dir, "full.log")

	shortLogger, shortCleanup, err := log.New(&log.Options{
		Format:      "json",
		AddSource:   true,
		FullSource:  false,
		OutputPaths: []string{shortPath},
	})
	if err != nil {
		t.Fatalf("New(short) failed: %v", err)
	}
	shortLogger.Info("short source")
	if err := shortCleanup(); err != nil {
		t.Fatalf("shortCleanup() failed: %v", err)
	}

	fullLogger, fullCleanup, err := log.New(&log.Options{
		Format:      "json",
		AddSource:   true,
		FullSource:  true,
		OutputPaths: []string{fullPath},
	})
	if err != nil {
		t.Fatalf("New(full) failed: %v", err)
	}
	fullLogger.Info("full source")
	if err := fullCleanup(); err != nil {
		t.Fatalf("fullCleanup() failed: %v", err)
	}

	shortBytes, err := os.ReadFile(shortPath)
	if err != nil {
		t.Fatalf("ReadFile(short) failed: %v", err)
	}
	var shortRec map[string]any
	if err := json.Unmarshal(shortBytes, &shortRec); err != nil {
		t.Fatalf("unmarshal short: %v", err)
	}
	shortSrc, ok := shortRec["source"].(string)
	if !ok {
		t.Fatalf("short source = %T (%v), want string dir/file.go:line", shortRec["source"], shortRec["source"])
	}
	wantShortPrefix := expectedShortSourcePrefix(t)
	if !strings.HasPrefix(shortSrc, wantShortPrefix) {
		t.Errorf("short source = %q, want prefix %q", shortSrc, wantShortPrefix)
	}

	fullBytes, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatalf("ReadFile(full) failed: %v", err)
	}
	var fullRec map[string]any
	if err := json.Unmarshal(fullBytes, &fullRec); err != nil {
		t.Fatalf("unmarshal full: %v", err)
	}
	fullSrcObj, ok := fullRec["source"].(map[string]any)
	if !ok {
		t.Fatalf("full source = %T (%v), want object with full file path", fullRec["source"], fullRec["source"])
	}
	_, wantFullFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	fullFile, _ := fullSrcObj["file"].(string)
	if fullFile != wantFullFile {
		t.Errorf("full source file = %q, want %q", fullFile, wantFullFile)
	}
}

func TestShortSourceOmitsEmptySourceForZeroPCRecord(t *testing.T) {
	prevDefault := slog.Default()
	prevLevel := log.Level()
	t.Cleanup(func() {
		slog.SetDefault(prevDefault)
		log.SetLevel(prevLevel)
	})

	logPath := filepath.Join(t.TempDir(), "zero-pc.log")
	cleanup, err := log.Init(&log.Options{
		Format:      "json",
		AddSource:   true,
		FullSource:  false,
		OutputPaths: []string{logPath},
	})
	if err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	defer func() { _ = cleanup() }()

	stdlog.Print("from stdlog without source")
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() failed: %v", err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	var rec map[string]any
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("unmarshal: %v (raw=%s)", err, string(data))
	}
	if src, exists := rec["source"]; exists {
		t.Fatalf("expected source to be omitted for zero-PC record, got %v", src)
	}
}

func TestNewHandlerMultiOutputAndComposeExternalHandler(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a.log")
	pathB := filepath.Join(dir, "b.log")

	h, cleanup, err := log.NewHandler(&log.Options{
		Service:     "billing",
		Format:      "json",
		OutputPaths: []string{pathA, pathB},
	})
	if err != nil {
		t.Fatalf("NewHandler() failed: %v", err)
	}

	var externalBuf bytes.Buffer
	external := slog.NewJSONHandler(&externalBuf, nil)
	combined := log.NewContextHandler(slog.NewMultiHandler(h, external))

	ctx := log.WithRequestID(context.Background(), "req-multi-1")
	ctx = log.WithClientIP(ctx, "203.0.113.10")
	slog.New(combined).WithGroup("http").InfoContext(ctx, "fanout message", "status", 200)

	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() failed: %v", err)
	}

	for _, p := range []string{pathA, pathB} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("ReadFile(%s) failed: %v", p, err)
		}
		line := strings.TrimSpace(string(data))
		if strings.Count(line, `"request_id"`) != 1 {
			t.Errorf("file %s emitted duplicate request_id: %s", p, line)
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal %s: %v", p, err)
		}
		if rec["msg"] != "fanout message" || rec["service"] != "billing" || rec["request_id"] != "req-multi-1" || rec["client_ip"] != "203.0.113.10" {
			t.Errorf("file %s unexpected record: %v", p, rec)
		}
		httpGroup, ok := rec["http"].(map[string]any)
		if !ok || httpGroup["status"] != float64(200) {
			t.Errorf("file %s http group = %v, want {status: 200}", p, rec["http"])
		}
	}

	extLine := strings.TrimSpace(externalBuf.String())
	if strings.Count(extLine, `"request_id"`) != 1 {
		t.Fatalf("external JSON expected single request_id: %s", extLine)
	}
	var extRec map[string]any
	if err := json.Unmarshal([]byte(extLine), &extRec); err != nil {
		t.Fatalf("unmarshal external: %v", err)
	}
	if extRec["request_id"] != "req-multi-1" || extRec["client_ip"] != "203.0.113.10" {
		t.Errorf("external record missing canonical fields: %v", extRec)
	}

	hStd, cleanupStd, err := log.NewHandler(&log.Options{
		OutputPaths: []string{"stdout", "stderr"},
	})
	if err != nil {
		t.Fatalf("NewHandler(stdout,stderr) failed: %v", err)
	}
	if hStd == nil || cleanupStd == nil {
		t.Fatal("NewHandler(stdout,stderr) returned nil handler or cleanup")
	}
	if err := cleanupStd(); err != nil {
		t.Fatalf("cleanupStd() failed: %v", err)
	}
	if _, err := os.Stdout.Stat(); err != nil {
		t.Fatalf("os.Stdout was closed by cleanup: %v", err)
	}
	if _, err := os.Stderr.Stat(); err != nil {
		t.Fatalf("os.Stderr was closed by cleanup: %v", err)
	}

	if _, _, err := log.NewHandler(&log.Options{Level: "bogus"}); err == nil {
		t.Fatal("NewHandler(invalid level) = nil error, want error")
	}

	blockingDir := filepath.Join(dir, "is-a-dir")
	if err := os.Mkdir(blockingDir, 0o755); err != nil {
		t.Fatalf("Mkdir failed: %v", err)
	}
	firstFile := filepath.Join(dir, "first.log")
	if _, _, err := log.NewHandler(&log.Options{
		OutputPaths: []string{firstFile, blockingDir},
	}); err == nil {
		t.Fatal("NewHandler(dir as file) = nil error, want error")
	}
}

func TestInitGlobalDefaultStdLogAndDynamicLevel(t *testing.T) {
	prevDefault := slog.Default()
	prevLevel := log.Level()
	t.Cleanup(func() {
		slog.SetDefault(prevDefault)
		log.SetLevel(prevLevel)
	})

	if got := log.Level(); got != slog.LevelInfo {
		t.Fatalf("initial Level() = %v, want %v", got, slog.LevelInfo)
	}

	logPath := filepath.Join(t.TempDir(), "global.log")
	cleanup, err := log.Init(&log.Options{
		Service:     "gateway",
		Level:       "info",
		Format:      "json",
		OutputPaths: []string{logPath},
	})
	if err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Errorf("cleanup() failed: %v", err)
		}
	}()

	if _, err := log.Init(&log.Options{Level: "invalid"}); err == nil {
		t.Fatal("Init(invalid) = nil error, want error")
	}
	if got := log.Level(); got != slog.LevelInfo {
		t.Errorf("Level() after failed Init = %v, want %v", got, slog.LevelInfo)
	}

	slog.Debug("dropped debug")
	slog.Info("visible info")
	stdlog.Println("from stdlib log")

	log.SetLevel(slog.LevelDebug)
	if got := log.Level(); got != slog.LevelDebug {
		t.Errorf("Level() after SetLevel(Debug) = %v, want %v", got, slog.LevelDebug)
	}
	slog.Debug("visible debug")

	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() failed: %v", err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	content := string(data)
	if strings.Contains(content, "dropped debug") {
		t.Errorf("output unexpectedly contains dropped debug record:\n%s", content)
	}
	for _, want := range []string{`"msg":"visible info"`, `"service":"gateway"`, `"msg":"from stdlib log"`, `"msg":"visible debug"`} {
		if !strings.Contains(content, want) {
			t.Errorf("output missing %q:\n%s", want, content)
		}
	}
}

func TestCustomLevelVarAndConcurrentLevelSwitch(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "concurrent.log")
	lv := new(slog.LevelVar)
	lv.Set(slog.LevelWarn)

	logger, cleanup, err := log.New(&log.Options{
		Format:      "json",
		OutputPaths: []string{logPath},
		LevelVar:    lv,
	})
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Errorf("cleanup() failed: %v", err)
		}
	}()

	logger.Info("filtered info")
	logger.Warn("kept warn")

	lv.Set(slog.LevelDebug)
	logger.Debug("now visible debug")

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 25 {
				if j%5 == 0 {
					lv.Set(slog.LevelDebug)
					log.SetLevel(slog.LevelInfo)
					_ = log.Level()
				}
				logger.Info("concurrent log", "worker", id, "iter", j)
			}
		}(i)
	}
	wg.Wait()

	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() failed: %v", err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	content := string(data)
	if strings.Contains(content, "filtered info") {
		t.Errorf("output unexpectedly contains filtered info:\n%s", content)
	}
	if !strings.Contains(content, `"msg":"kept warn"`) {
		t.Errorf("output missing kept warn:\n%s", content)
	}
	if !strings.Contains(content, `"msg":"now visible debug"`) {
		t.Errorf("output missing now visible debug:\n%s", content)
	}
}

func TestFailedInitOrNewPreservesExternalLevelVar(t *testing.T) {
	prevDefault := slog.Default()
	prevLevel := log.Level()
	t.Cleanup(func() {
		slog.SetDefault(prevDefault)
		log.SetLevel(prevLevel)
	})

	blockingDir := t.TempDir()
	lv := new(slog.LevelVar)
	lv.Set(slog.LevelInfo)

	if _, _, err := log.New(&log.Options{
		Level:       "error",
		OutputPaths: []string{blockingDir},
		LevelVar:    lv,
	}); err == nil {
		t.Fatal("New(dir as output path) = nil error, want error")
	}
	if got := lv.Level(); got != slog.LevelInfo {
		t.Fatalf("external LevelVar mutated on failed New: got %v, want %v", got, slog.LevelInfo)
	}

	if _, err := log.Init(&log.Options{
		Level:       "error",
		OutputPaths: []string{blockingDir},
		LevelVar:    lv,
	}); err == nil {
		t.Fatal("Init(dir as output path) = nil error, want error")
	}
	if got := lv.Level(); got != slog.LevelInfo {
		t.Fatalf("external LevelVar mutated on failed Init: got %v, want %v", got, slog.LevelInfo)
	}
}

func TestInitConcurrentKeepsGlobalLevelSyncedWithDefault(t *testing.T) {
	prevDefault := slog.Default()
	prevLevel := log.Level()
	t.Cleanup(func() {
		slog.SetDefault(prevDefault)
		log.SetLevel(prevLevel)
	})

	dir := t.TempDir()
	pathA := filepath.Join(dir, "a.log")
	pathB := filepath.Join(dir, "b.log")

	for range 20 {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			cleanup, err := log.Init(&log.Options{Level: "debug", OutputPaths: []string{pathA}})
			if err != nil {
				t.Errorf("Init(debug) failed: %v", err)
			}
			_ = cleanup()
		}()
		go func() {
			defer wg.Done()
			cleanup, err := log.Init(&log.Options{Level: "error", OutputPaths: []string{pathB}})
			if err != nil {
				t.Errorf("Init(error) failed: %v", err)
			}
			_ = cleanup()
		}()
		wg.Wait()

		log.SetLevel(slog.LevelWarn)
		if !slog.Default().Enabled(context.Background(), slog.LevelWarn) {
			t.Fatal("slog.Default() does not reflect SetLevel(Warn) after concurrent Init")
		}
		if slog.Default().Enabled(context.Background(), slog.LevelInfo) {
			t.Fatal("slog.Default() still enabled for Info after SetLevel(Warn)")
		}
	}
}

func TestErrorPathsReturnNonNilNoopCleanup(t *testing.T) {
	blockingDir := t.TempDir()
	cases := []struct {
		name string
		opts *log.Options
	}{
		{"invalid level", &log.Options{Level: "invalid"}},
		{"open output failure", &log.Options{OutputPaths: []string{blockingDir}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, cleanup, err := log.NewHandler(tc.opts); err == nil {
				t.Fatal("NewHandler() = nil error, want error")
			} else if cleanup == nil {
				t.Fatal("NewHandler() returned nil cleanup on error")
			} else if cerr := cleanup(); cerr != nil {
				t.Fatalf("NewHandler() error cleanup() = %v, want nil", cerr)
			}

			if _, cleanup, err := log.New(tc.opts); err == nil {
				t.Fatal("New() = nil error, want error")
			} else if cleanup == nil {
				t.Fatal("New() returned nil cleanup on error")
			} else if cerr := cleanup(); cerr != nil {
				t.Fatalf("New() error cleanup() = %v, want nil", cerr)
			}

			if cleanup, err := log.Init(tc.opts); err == nil {
				t.Fatal("Init() = nil error, want error")
			} else if cleanup == nil {
				t.Fatal("Init() returned nil cleanup on error")
			} else if cerr := cleanup(); cerr != nil {
				t.Fatalf("Init() error cleanup() = %v, want nil", cerr)
			}
		})
	}
}

func TestConsoleOutputFormatAutoColorPolicy(t *testing.T) {
	t.Run("file output disables color even when EnableColor is true", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		logPath := filepath.Join(t.TempDir(), "console.log")

		logger, cleanup, err := log.New(&log.Options{
			Service:     "dev-svc",
			Format:      "CONSOLE",
			EnableColor: true,
			AddSource:   true,
			OutputPaths: []string{logPath},
		})
		if err != nil {
			t.Fatalf("New() failed: %v", err)
		}
		logger.Info("file console entry", "env", "local")
		if err := cleanup(); err != nil {
			t.Fatalf("cleanup() failed: %v", err)
		}

		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile failed: %v", err)
		}
		line := strings.TrimSpace(string(data))
		if strings.Contains(line, "\x1b[") {
			t.Errorf("file console output must not contain ANSI color codes: %q", line)
		}
		for _, want := range []string{"INFO ", expectedShortSourcePrefix(t), "file console entry", "service=dev-svc", "env=local"} {
			if !strings.Contains(line, want) {
				t.Errorf("file console output %q missing %q", line, want)
			}
		}
	})

	t.Run("stdout honors EnableColor and NO_COLOR", func(t *testing.T) {
		cases := []struct {
			name        string
			noColor     string
			enableColor bool
			wantANSI    bool
		}{
			{"color enabled and NO_COLOR empty", "", true, true},
			{"color enabled but NO_COLOR set", "1", true, false},
			{"color disabled and NO_COLOR empty", "", false, false},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("NO_COLOR", tc.noColor)

				out := captureStdout(t, func() {
					logger, cleanup, err := log.New(&log.Options{
						Format:      "console",
						EnableColor: tc.enableColor,
						OutputPaths: []string{"stdout"},
					})
					if err != nil {
						t.Fatalf("New() failed: %v", err)
					}
					logger.Warn("stdout message")
					if err := cleanup(); err != nil {
						t.Fatalf("cleanup() failed: %v", err)
					}
				})

				hasANSI := strings.Contains(out, "\x1b[")
				if hasANSI != tc.wantANSI {
					t.Errorf("stdout output ANSI=%v, want %v (output=%q)", hasANSI, tc.wantANSI, out)
				}
				if !strings.Contains(out, "stdout message") {
					t.Errorf("stdout output missing message: %q", out)
				}
			})
		}
	})

	t.Run("mixed stdout and file fanout colors only stdout", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		logPath := filepath.Join(t.TempDir(), "mixed.log")

		out := captureStdout(t, func() {
			logger, cleanup, err := log.New(&log.Options{
				Format:      "console",
				EnableColor: true,
				OutputPaths: []string{"stdout", logPath},
			})
			if err != nil {
				t.Fatalf("New() failed: %v", err)
			}
			logger.Error("mixed target msg")
			if err := cleanup(); err != nil {
				t.Fatalf("cleanup() failed: %v", err)
			}
		})

		if !strings.Contains(out, "\x1b[") {
			t.Errorf("stdout expected ANSI color codes, got: %q", out)
		}
		fileData, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile failed: %v", err)
		}
		if strings.Contains(string(fileData), "\x1b[") {
			t.Errorf("file target must not contain ANSI color codes, got: %q", string(fileData))
		}
		if !strings.Contains(string(fileData), "mixed target msg") {
			t.Errorf("file target missing message: %q", string(fileData))
		}
	})
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() failed: %v", err)
	}
	orig := os.Stdout
	os.Stdout = w
	defer func() {
		os.Stdout = orig
	}()

	fn()

	if err := w.Close(); err != nil {
		t.Fatalf("close write pipe failed: %v", err)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe failed: %v", err)
	}
	_ = r.Close()
	return string(data)
}

func expectedShortSourcePrefix(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(1)
	if !ok {
		t.Fatal("runtime.Caller(1) failed")
	}
	slashed := filepath.ToSlash(file)
	return path.Base(path.Dir(slashed)) + "/" + path.Base(slashed) + ":"
}
