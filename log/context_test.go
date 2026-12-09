package log_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/slogtest"

	"github.com/yuqianzhong/quay/log"
)

func TestWithAttrsAndAttrsFromContext(t *testing.T) {
	if got := log.AttrsFromContext(context.Background()); len(got) != 0 {
		t.Fatalf("AttrsFromContext(Background) = %v, want empty", got)
	}
	var nilCtx context.Context
	if got := log.AttrsFromContext(nilCtx); len(got) != 0 {
		t.Fatalf("AttrsFromContext(nil) = %v, want empty", got)
	}

	base := context.Background()
	if got := log.WithAttrs(base, slog.Attr{}); got != base {
		t.Error("WithAttrs with only empty attr did not return original ctx")
	}

	ctx := log.WithAttrs(base,
		slog.String("request_id", "req-1"),
		slog.Attr{},
		slog.String("actor", "anon"),
		slog.String("order_id", "ord-100"),
	)
	ctx = log.WithAttrs(ctx,
		slog.String("actor", "u-42"),
		slog.Int("attempt", 2),
	)

	attrs := log.AttrsFromContext(ctx)
	want := map[string]slog.Value{
		"request_id": slog.StringValue("req-1"),
		"actor":      slog.StringValue("u-42"),
		"order_id":   slog.StringValue("ord-100"),
		"attempt":    slog.IntValue(2),
	}
	if len(attrs) != len(want) {
		t.Fatalf("len(AttrsFromContext) = %d, want %d (%v)", len(attrs), len(want), attrs)
	}
	for _, a := range attrs {
		wv, ok := want[a.Key]
		if !ok {
			t.Errorf("unexpected attr key %q", a.Key)
			continue
		}
		if !a.Value.Equal(wv) {
			t.Errorf("attr %q = %v, want %v", a.Key, a.Value, wv)
		}
	}

	attrs[0] = slog.String("corrupted", "bad")
	again := log.AttrsFromContext(ctx)
	for _, a := range again {
		if a.Key == "corrupted" {
			t.Fatal("mutating AttrsFromContext slice leaked into context state")
		}
	}
}

func TestCanonicalContextFields(t *testing.T) {
	if log.RequestIDKey != "request_id" {
		t.Errorf("RequestIDKey = %q, want %q", log.RequestIDKey, "request_id")
	}
	if log.ClientIPKey != "client_ip" {
		t.Errorf("ClientIPKey = %q, want %q", log.ClientIPKey, "client_ip")
	}

	var nilCtx context.Context
	if got := log.RequestIDFromContext(nilCtx); got != "" {
		t.Errorf("RequestIDFromContext(nil) = %q, want empty", got)
	}
	if got := log.ClientIPFromContext(nilCtx); got != "" {
		t.Errorf("ClientIPFromContext(nil) = %q, want empty", got)
	}

	tests := []struct {
		name   string
		attach func(context.Context, string) context.Context
		read   func(context.Context) string
		key    string
		val    string
		next   string
	}{
		{"request_id", log.WithRequestID, log.RequestIDFromContext, log.RequestIDKey, "req-abc", "req-xyz"},
		{"client_ip", log.WithClientIP, log.ClientIPFromContext, log.ClientIPKey, "203.0.113.9", "198.51.100.7"},
	}

	base := context.Background()
	ctx := base
	for _, tc := range tests {
		if same := tc.attach(base, ""); same != base {
			t.Errorf("%s(ctx, \"\") did not return original context", tc.name)
		}
		ctx = tc.attach(ctx, tc.val)
		if got := tc.read(ctx); got != tc.val {
			t.Errorf("%s read = %q, want %q", tc.name, got, tc.val)
		}
		ctx = tc.attach(ctx, tc.next)
		if got := tc.read(ctx); got != tc.next {
			t.Errorf("%s read after overwrite = %q, want %q", tc.name, got, tc.next)
		}
		if same := tc.attach(ctx, ""); same != ctx {
			t.Errorf("%s(existing, \"\") did not return original context", tc.name)
		}
	}

	attrs := log.AttrsFromContext(ctx)
	if len(attrs) != len(tests) {
		t.Fatalf("got %d canonical attrs, want %d: %v", len(attrs), len(tests), attrs)
	}

	got := make(map[string]string, len(attrs))
	for _, a := range attrs {
		got[a.Key] = a.Value.String()
	}
	for _, tc := range tests {
		if got[tc.key] != tc.next {
			t.Errorf("canonical field %q = %q, want %q", tc.key, got[tc.key], tc.next)
		}
	}
}

func TestWithAttrsConcurrentDerivationIsolation(t *testing.T) {
	parent := log.WithAttrs(context.Background(), slog.String("request_id", "req-shared"))

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			child := log.WithAttrs(parent, slog.Int("worker", id))
			child = log.WithAttrs(child, slog.String("scope", "child"))

			attrs := log.AttrsFromContext(child)
			foundWorker := -1
			for _, a := range attrs {
				if a.Key == "worker" {
					foundWorker = int(a.Value.Int64())
				}
			}
			if foundWorker != id {
				t.Errorf("child worker = %d, want %d", foundWorker, id)
			}
		}(i)
	}
	wg.Wait()

	parentAttrs := log.AttrsFromContext(parent)
	if len(parentAttrs) != 1 || parentAttrs[0].Key != "request_id" {
		t.Fatalf("parent attrs mutated: %v", parentAttrs)
	}
}

func TestContextHandlerTopLevelWithGroupAndDisabledLevel(t *testing.T) {
	var buf bytes.Buffer
	inner := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})
	h := log.NewContextHandler(inner)

	if h.Enabled(context.Background(), slog.LevelDebug) {
		t.Fatal("Enabled(Debug) = true, want false when inner level is Info")
	}
	if !h.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("Enabled(Info) = false, want true when inner level is Info")
	}

	ctx := log.WithAttrs(context.Background(),
		slog.String("request_id", "req-99"),
		slog.String("actor", "anon"),
	)
	ctx = log.WithAttrs(ctx,
		slog.String("actor", "u-7"),
		slog.String("order_id", "ord-5"),
	)

	logger := slog.New(h).
		With("component", "router").
		WithGroup("http").
		With("method", "GET")

	logger.DebugContext(ctx, "skipped debug", "status", 200)
	if buf.Len() != 0 {
		t.Fatalf("expected empty buffer for disabled level, got: %s", buf.String())
	}

	logger.InfoContext(ctx, "handled request", "status", 200)

	line := strings.TrimSpace(buf.String())
	if strings.Count(line, `"actor"`) != 1 {
		t.Errorf("expected single actor key in JSON line, got: %s", line)
	}

	var rec map[string]any
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("unmarshal JSON: %v (line: %s)", err, line)
	}
	if rec["request_id"] != "req-99" {
		t.Errorf("top-level request_id = %v, want req-99", rec["request_id"])
	}
	if rec["actor"] != "u-7" {
		t.Errorf("top-level actor = %v, want u-7", rec["actor"])
	}
	if rec["order_id"] != "ord-5" {
		t.Errorf("top-level order_id = %v, want ord-5", rec["order_id"])
	}
	if rec["component"] != "router" {
		t.Errorf("top-level component = %v, want router", rec["component"])
	}

	httpGroup, ok := rec["http"].(map[string]any)
	if !ok {
		t.Fatalf("http group = %T (%v), want map", rec["http"], rec["http"])
	}
	if httpGroup["method"] != "GET" {
		t.Errorf("http.method = %v, want GET", httpGroup["method"])
	}
	if httpGroup["status"] != float64(200) {
		t.Errorf("http.status = %v, want 200", httpGroup["status"])
	}
	if _, leaked := httpGroup["request_id"]; leaked {
		t.Errorf("Context Attribute leaked into http group: %v", httpGroup)
	}
}

func TestContextHandlerSlogtestCompliance(t *testing.T) {
	var buf bytes.Buffer
	h := log.NewContextHandler(slog.NewJSONHandler(&buf, nil))

	results := func() []map[string]any {
		var ms []map[string]any
		for line := range bytes.SplitSeq(buf.Bytes(), []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal(line, &m); err != nil {
				t.Fatalf("unmarshal slogtest line %q: %v", string(line), err)
			}
			ms = append(ms, m)
		}
		return ms
	}

	if err := slogtest.TestHandler(h, results); err != nil {
		t.Fatalf("slogtest.TestHandler(ContextHandler) failed:\n%v", err)
	}
}

type mutatingAttrsHandler struct {
	slog.Handler
}

func (m *mutatingAttrsHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	for i := range attrs {
		attrs[i].Key = "mutated_" + attrs[i].Key
	}
	return &mutatingAttrsHandler{Handler: m.Handler.WithAttrs(attrs)}
}

func (m *mutatingAttrsHandler) WithGroup(name string) slog.Handler {
	return &mutatingAttrsHandler{Handler: m.Handler.WithGroup(name)}
}

func TestContextHandlerIsolatesSlicesOwnedByDownstreamWithAttrs(t *testing.T) {
	var buf bytes.Buffer
	inner := &mutatingAttrsHandler{Handler: slog.NewJSONHandler(&buf, nil)}
	h := log.NewContextHandler(inner)

	ctx := log.WithAttrs(context.Background(), slog.String("request_id", "req-immut"))
	logger := slog.New(h).With("static", "v1").WithGroup("http")

	logger.InfoContext(ctx, "first call")
	logger.InfoContext(ctx, "second call")

	attrs := log.AttrsFromContext(ctx)
	if len(attrs) != 1 || attrs[0].Key != "request_id" || attrs[0].Value.String() != "req-immut" {
		t.Fatalf("ctx attributes corrupted by downstream WithAttrs: %v", attrs)
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2:\n%s", len(lines), buf.String())
	}
	for i, line := range lines {
		if strings.Contains(line, "mutated_mutated_") {
			t.Errorf("line %d saw compounded mutation of shared slice: %s", i, line)
		}
		if !strings.Contains(line, `"mutated_request_id":"req-immut"`) {
			t.Errorf("line %d missing expected mutated_request_id: %s", i, line)
		}
		if !strings.Contains(line, `"mutated_static":"v1"`) {
			t.Errorf("line %d missing expected mutated_static: %s", i, line)
		}
	}
}

func TestWithAttrsDeduplicatesInlineGroups(t *testing.T) {
	base := context.Background()
	if got := log.WithAttrs(base, slog.Group("", slog.Attr{})); got != base {
		t.Error("WithAttrs with empty inline group did not return original ctx")
	}

	ctx := log.WithAttrs(base, slog.String("request_id", "first"))
	ctx = log.WithAttrs(ctx, slog.Group("", slog.String("request_id", "old"), slog.String("region", "ap")))
	ctx = log.WithAttrs(ctx, slog.String("request_id", "new"))

	var buf bytes.Buffer
	logger := slog.New(log.NewContextHandler(slog.NewJSONHandler(&buf, nil)))
	logger.InfoContext(ctx, "inline group dedup")

	line := strings.TrimSpace(buf.String())
	if strings.Count(line, `"request_id"`) != 1 {
		t.Fatalf("expected single request_id key in JSON, got: %s", line)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rec["request_id"] != "new" {
		t.Errorf("request_id = %v, want %q", rec["request_id"], "new")
	}
	if rec["region"] != "ap" {
		t.Errorf("region = %v, want %q", rec["region"], "ap")
	}
}

func TestWithAttrsSkipsEmptyGroupsWithoutClobbering(t *testing.T) {
	ctx := log.WithAttrs(context.Background(), slog.String("request_id", "r1"))

	if got := log.WithAttrs(ctx, slog.Group("request_id")); got != ctx {
		t.Error("WithAttrs with empty named group did not return original ctx")
	}
	if got := log.WithAttrs(ctx, slog.Group("request_id", slog.Attr{})); got != ctx {
		t.Error("WithAttrs with group of empty attr did not return original ctx")
	}
	if got := log.WithAttrs(ctx, slog.Group("request_id", slog.Group("nested"))); got != ctx {
		t.Error("WithAttrs with nested empty group did not return original ctx")
	}

	ctx = log.WithAttrs(ctx, slog.String("region", "us"), slog.Group("request_id"))

	var buf bytes.Buffer
	logger := slog.New(log.NewContextHandler(slog.NewJSONHandler(&buf, nil)))
	logger.InfoContext(ctx, "after empty group")

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, buf.String())
	}
	if rec["request_id"] != "r1" {
		t.Errorf("request_id = %v, want %q (line: %s)", rec["request_id"], "r1", buf.String())
	}
	if rec["region"] != "us" {
		t.Errorf("region = %v, want %q", rec["region"], "us")
	}
}

type mutableLogValuer struct {
	val string
}

func (m *mutableLogValuer) LogValue() slog.Value {
	return slog.StringValue(m.val)
}

func TestContextHandlerWithAttrsResolvesLogValuerConsistently(t *testing.T) {
	var buf bytes.Buffer
	h := log.NewContextHandler(slog.NewJSONHandler(&buf, nil))

	job := &mutableLogValuer{val: "job-A"}
	nested := &mutableLogValuer{val: "nested-A"}
	logger := slog.New(h).With("job", job, slog.Group("meta", slog.Any("nested", nested)))

	job.val = "job-B"
	nested.val = "nested-B"

	logger.Info("without ctx attrs")
	logger.InfoContext(log.WithAttrs(context.Background(), slog.String("request_id", "req-1")), "with ctx attrs")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2:\n%s", len(lines), buf.String())
	}
	for i, line := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %d unmarshal: %v (%s)", i, err, line)
		}
		if rec["job"] != "job-A" {
			t.Errorf("line %d job = %v, want job-A (line: %s)", i, rec["job"], line)
		}
		meta, ok := rec["meta"].(map[string]any)
		if !ok || meta["nested"] != "nested-A" {
			t.Errorf("line %d meta = %v, want {nested: nested-A}", i, rec["meta"])
		}
	}
}

type auditSidecarHandler struct {
	slog.Handler
	audit *slog.Logger
}

func (h *auditSidecarHandler) Handle(ctx context.Context, r slog.Record) error {
	h.audit.InfoContext(ctx, "audit entry", "source_msg", r.Message)
	return h.Handler.Handle(ctx, r)
}

func (h *auditSidecarHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &auditSidecarHandler{Handler: h.Handler.WithAttrs(attrs), audit: h.audit}
}

func (h *auditSidecarHandler) WithGroup(name string) slog.Handler {
	return &auditSidecarHandler{Handler: h.Handler.WithGroup(name), audit: h.audit}
}

func TestContextHandlerDoesNotSuppressIndependentLoggerInDownstreamHandle(t *testing.T) {
	var bizBuf, auditBuf bytes.Buffer
	auditLogger := slog.New(log.NewContextHandler(slog.NewJSONHandler(&auditBuf, nil)))

	inner := &auditSidecarHandler{
		Handler: slog.NewJSONHandler(&bizBuf, nil),
		audit:   auditLogger,
	}
	bizLogger := slog.New(log.NewContextHandler(inner))

	ctx := log.WithAttrs(context.Background(), slog.String("request_id", "r42"))
	bizLogger.InfoContext(ctx, "business event")

	for name, raw := range map[string]string{
		"business": strings.TrimSpace(bizBuf.String()),
		"audit":    strings.TrimSpace(auditBuf.String()),
	} {
		if strings.Count(raw, `"request_id"`) != 1 {
			t.Fatalf("%s JSON expected single request_id, got: %s", name, raw)
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			t.Fatalf("unmarshal %s: %v (%s)", name, err, raw)
		}
		if rec["request_id"] != "r42" {
			t.Errorf("%s request_id = %v, want r42", name, rec["request_id"])
		}
	}
}

func TestNestedContextHandlerDeduplicatesRecord(t *testing.T) {
	var bufA, bufB bytes.Buffer
	innerA := log.NewContextHandler(slog.NewJSONHandler(&bufA, nil))
	innerB := slog.NewJSONHandler(&bufB, nil)

	combined := log.NewContextHandler(slog.NewMultiHandler(innerA, innerB))
	logger := slog.New(combined).WithGroup("http")

	ctx := log.WithAttrs(context.Background(), slog.String("request_id", "req-nested"))
	logger.InfoContext(ctx, "fanout", "status", 200)

	for name, raw := range map[string]string{
		"innerA": strings.TrimSpace(bufA.String()),
		"innerB": strings.TrimSpace(bufB.String()),
	} {
		if strings.Count(raw, `"request_id"`) != 1 {
			t.Fatalf("%s emitted duplicate request_id: %s", name, raw)
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			t.Fatalf("unmarshal %s: %v (%s)", name, err, raw)
		}
		if rec["request_id"] != "req-nested" {
			t.Errorf("%s request_id = %v, want req-nested", name, rec["request_id"])
		}
		httpGroup, ok := rec["http"].(map[string]any)
		if !ok || httpGroup["status"] != float64(200) {
			t.Errorf("%s http group = %v, want {status: 200}", name, rec["http"])
		}
	}
}
