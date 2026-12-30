package httpx_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/yuqianzhong/quay/errs"
	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/log"
)

type logEntry struct {
	Level   slog.Level
	Message string
	Attrs   map[string]any
}

type memoryLogHandler struct {
	mu      *sync.Mutex
	entries *[]logEntry
	attrs   []slog.Attr
	groups  []string
}

func newMemoryLogHandler() (*memoryLogHandler, *slog.Logger) {
	h := &memoryLogHandler{
		mu:      &sync.Mutex{},
		entries: &[]logEntry{},
	}
	logger := slog.New(log.NewContextHandler(h))
	return h, logger
}

func (h *memoryLogHandler) Enabled(_ context.Context, _ slog.Level) bool {
	return true
}

func (h *memoryLogHandler) Handle(_ context.Context, r slog.Record) error {
	flat := make(map[string]any)
	for _, a := range h.attrs {
		addAttrToMap(flat, nil, a)
	}
	r.Attrs(func(a slog.Attr) bool {
		addAttrToMap(flat, h.groups, a)
		return true
	})

	h.mu.Lock()
	*h.entries = append(*h.entries, logEntry{
		Level:   r.Level,
		Message: r.Message,
		Attrs:   flat,
	})
	h.mu.Unlock()
	return nil
}

func (h *memoryLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	merged := slices.Clone(h.attrs)
	for _, a := range attrs {
		if len(h.groups) > 0 {
			for _, v := range slices.Backward(h.groups) {
				a = slog.Group(v, a)
			}
		}
		merged = append(merged, a)
	}
	return &memoryLogHandler{
		mu:      h.mu,
		entries: h.entries,
		attrs:   merged,
		groups:  slices.Clone(h.groups),
	}
}

func (h *memoryLogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &memoryLogHandler{
		mu:      h.mu,
		entries: h.entries,
		attrs:   slices.Clone(h.attrs),
		groups:  append(slices.Clone(h.groups), name),
	}
}

func (h *memoryLogHandler) Entries() []logEntry {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(*h.entries)
}

func (h *memoryLogHandler) Reset() {
	h.mu.Lock()
	*h.entries = nil
	h.mu.Unlock()
}

func addAttrToMap(dst map[string]any, groups []string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		subGroups := groups
		if a.Key != "" {
			subGroups = append(slices.Clone(groups), a.Key)
		}
		for _, child := range a.Value.Group() {
			addAttrToMap(dst, subGroups, child)
		}
		return
	}
	key := a.Key
	if len(groups) > 0 {
		key = strings.Join(append(slices.Clone(groups), a.Key), ".")
	}
	dst[key] = a.Value.Any()
}

func decodeErrorBody(t *testing.T, resp *http.Response) (httpx.ErrorResponse, map[string]any) {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body failed: %v", err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		t.Fatalf("unmarshal error body failed: %v (raw=%q)", err, string(raw))
	}
	var errResp httpx.ErrorResponse
	if err := json.Unmarshal(raw, &errResp); err != nil {
		t.Fatalf("unmarshal ErrorResponse failed: %v (raw=%q)", err, string(raw))
	}
	return errResp, rawMap
}

func TestErrorResponseParams(t *testing.T) {
	t.Parallel()

	tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
	bizErr := tpl.WithParams(map[string]any{"max_mb": 100, "allowed": []string{"png", "jpg"}}).
		Wrap(errors.New("private detail"))
	want := map[string]any{
		"code":    "upload.too_large",
		"message": "file too large",
		"params":  map[string]any{"max_mb": float64(100), "allowed": []any{"png", "jpg"}},
	}
	eh := httpx.NewErrorHandler()
	for name, handler := range map[string]http.HandlerFunc{
		"WriteError": func(w http.ResponseWriter, r *http.Request) {
			eh.WriteError(w, r, fmt.Errorf("upload: %w", bizErr))
		},
		"Handle": httpx.Handle(func(http.ResponseWriter, *http.Request) error {
			return bizErr
		}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodPost, "/upload", nil)
			req.Header.Set(httpx.HeaderRequestID, "request-11")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			resp := rec.Result()
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest || resp.Header.Get(httpx.HeaderRequestID) != "request-11" {
				t.Fatalf("status = %d, headers = %v", resp.StatusCode, resp.Header)
			}
			body, raw := decodeErrorBody(t, resp)
			if !reflect.DeepEqual(raw, want) || !reflect.DeepEqual(body.Params, want["params"]) {
				t.Fatalf("error response = %#v, want %#v", raw, want)
			}
		})
	}
}

func TestWriteErrorPreservesZeroQuotaInResponseAndJSONLog(t *testing.T) {
	t.Parallel()

	type quota struct {
		Left int `json:"left,omitempty"`
	}
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
	tpl := errs.New("ai.insufficient_credits", errs.PreconditionFailed, "insufficient credits")
	rec := httptest.NewRecorder()
	eh.WriteError(rec, httptest.NewRequest(http.MethodPost, "/generate", nil), tpl.WithParams(map[string]any{"quota": quota{}}))

	var body httpx.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	var record struct {
		Err httpx.ErrorResponse `json:"err"`
	}
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"quota": map[string]any{"left": float64(0)}}
	if !reflect.DeepEqual(body.Params, want) || !reflect.DeepEqual(record.Err.Params, want) {
		t.Fatalf("response params = %#v, log params = %#v, want %#v", body.Params, record.Err.Params, want)
	}
}

func TestWriteErrorPreservesResponseWithoutUsableParams(t *testing.T) {
	t.Parallel()

	tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
	eh := httpx.NewErrorHandler()
	for name, params := range map[string]map[string]any{
		"nil":           nil,
		"empty":         {},
		"not encodable": {"max_mb": make(chan int)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			eh.WriteError(rec, httptest.NewRequest(http.MethodPost, "/upload", nil), tpl.WithParams(params))
			resp := rec.Result()
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest || resp.Header.Get(httpx.HeaderRequestID) == "" {
				t.Fatalf("status = %d, headers = %v", resp.StatusCode, resp.Header)
			}
			_, raw := decodeErrorBody(t, resp)
			if len(raw) != 2 || raw["code"] != "upload.too_large" || raw["message"] != "file too large" {
				t.Fatalf("error response = %#v, want only code and message", raw)
			}
		})
	}
}

func TestChiRouterInteropAndErrorProtocol(t *testing.T) {
	t.Parallel()

	errOrderNotFound := errs.New("order.not_found", errs.NotFound, "order not found")
	mem, logger := newMemoryLogHandler()
	eh := httpx.NewErrorHandler(httpx.WithLogger(logger))

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := log.WithRequestID(r.Context(), "req-chi-001")
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})

	r.Get("/orders/{id}", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
		id := chi.URLParam(r, "id")
		if id == "missing" {
			return errOrderNotFound.Wrap(errors.New("sql: no rows in result set"))
		}
		return httpx.WriteJSON(w, http.StatusOK, map[string]string{"id": id})
	}))

	r.Get("/std", func(w http.ResponseWriter, r *http.Request) {
		eh.WriteError(w, r, errOrderNotFound)
	})

	srv := httptest.NewServer(r)
	defer srv.Close()

	resp, err := srv.Client().Get(srv.URL + "/orders/42")
	if err != nil {
		t.Fatalf("GET /orders/42 failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /orders/42 status = %d, want 200", resp.StatusCode)
	}
	var okPayload map[string]string
	if err := json.Unmarshal(body, &okPayload); err != nil {
		t.Fatalf("unmarshal success body failed: %v", err)
	}
	if len(okPayload) != 1 || okPayload["id"] != "42" {
		t.Fatalf("success body = %#v, want {id:42}", okPayload)
	}
	if len(mem.Entries()) != 0 {
		t.Fatalf("unexpected logs on success: %+v", mem.Entries())
	}

	resp, err = srv.Client().Get(srv.URL + "/orders/missing")
	if err != nil {
		t.Fatalf("GET /orders/missing failed: %v", err)
	}
	errResp, rawMap := decodeErrorBody(t, resp)
	resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if rid := resp.Header.Get(httpx.HeaderRequestID); rid != "req-chi-001" {
		t.Fatalf("X-Request-ID = %q, want %q", rid, "req-chi-001")
	}
	if len(rawMap) != 2 || errResp.Code != "order.not_found" || errResp.Message != "order not found" {
		t.Fatalf("error body = %#v, want {code:order.not_found, message:order not found}", rawMap)
	}

	entries := mem.Entries()
	if len(entries) != 1 {
		t.Fatalf("log entries = %d, want 1", len(entries))
	}
	if entries[0].Level != slog.LevelWarn {
		t.Fatalf("4xx log level = %v, want Warn", entries[0].Level)
	}
	if entries[0].Attrs["request_id"] != "req-chi-001" {
		t.Fatalf("log request_id = %v, want req-chi-001", entries[0].Attrs["request_id"])
	}
	if entries[0].Attrs["err.cause"] != "sql: no rows in result set" {
		t.Fatalf("log err.cause = %v, want underlying cause", entries[0].Attrs["err.cause"])
	}

	mem.Reset()
	resp, err = srv.Client().Get(srv.URL + "/std")
	if err != nil {
		t.Fatalf("GET /std failed: %v", err)
	}
	errResp, _ = decodeErrorBody(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || errResp.Code != "order.not_found" {
		t.Fatalf("GET /std got status=%d resp=%+v, want 404/order.not_found", resp.StatusCode, errResp)
	}
}

func TestBusinessErrorKindsLoggingAndOverrides(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		kind      errs.Kind
		wantHTTP  int
		wantLevel slog.Level
	}{
		{name: "InvalidArgument", kind: errs.InvalidArgument, wantHTTP: 400, wantLevel: slog.LevelWarn},
		{name: "Unauthenticated", kind: errs.Unauthenticated, wantHTTP: 401, wantLevel: slog.LevelWarn},
		{name: "PermissionDenied", kind: errs.PermissionDenied, wantHTTP: 403, wantLevel: slog.LevelWarn},
		{name: "NotFound", kind: errs.NotFound, wantHTTP: 404, wantLevel: slog.LevelWarn},
		{name: "Conflict", kind: errs.Conflict, wantHTTP: 409, wantLevel: slog.LevelWarn},
		{name: "PreconditionFailed", kind: errs.PreconditionFailed, wantHTTP: 412, wantLevel: slog.LevelWarn},
		{name: "TooManyRequests", kind: errs.TooManyRequests, wantHTTP: 429, wantLevel: slog.LevelWarn},
		{name: "Internal", kind: errs.Internal, wantHTTP: 500, wantLevel: slog.LevelError},
		{name: "Unavailable", kind: errs.Unavailable, wantHTTP: 503, wantLevel: slog.LevelError},
		{name: "DeadlineExceeded", kind: errs.DeadlineExceeded, wantHTTP: 504, wantLevel: slog.LevelError},
	}

	for _, tc := range cases {
		code := "test." + tc.kind.String()
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mem, logger := newMemoryLogHandler()
			eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
			tpl := errs.New(code, tc.kind, "msg-"+tc.name)

			srv := httptest.NewServer(eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
				return tpl.Wrap(errors.New("secret-internal-detail"))
			}))
			defer srv.Close()

			resp, err := srv.Client().Get(srv.URL)
			if err != nil {
				t.Fatalf("GET failed: %v", err)
			}
			errResp, rawMap := decodeErrorBody(t, resp)
			resp.Body.Close()

			if resp.StatusCode != tc.wantHTTP {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantHTTP)
			}
			if len(rawMap) != 2 || errResp.Code != code || errResp.Message != "msg-"+tc.name {
				t.Fatalf("body = %#v, want code=%q message=%q", rawMap, code, "msg-"+tc.name)
			}
			if strings.Contains(errResp.Message, "secret-internal-detail") {
				t.Fatalf("message leaked cause: %q", errResp.Message)
			}
			rid := resp.Header.Get(httpx.HeaderRequestID)
			if rid == "" {
				t.Fatal("X-Request-ID header is empty")
			}

			entries := mem.Entries()
			if len(entries) != 1 {
				t.Fatalf("entries = %d, want 1", len(entries))
			}
			if entries[0].Level != tc.wantLevel {
				t.Fatalf("log level = %v, want %v", entries[0].Level, tc.wantLevel)
			}
			if entries[0].Attrs["request_id"] != rid {
				t.Fatalf("log request_id = %v, want %q", entries[0].Attrs["request_id"], rid)
			}
		})
	}
}

func TestUnknownErrorAndCustomFallbackTemplate(t *testing.T) {
	t.Parallel()

	t.Run("DefaultFallback500HidesRawErrorAndLogsCauseAndStack", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))

		srv := httptest.NewServer(eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errors.New("pq: password authentication failed for user admin")
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		errResp, rawMap := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", resp.StatusCode)
		}
		if len(rawMap) != 2 || errResp.Code != "common.internal_error" || errResp.Message != httpx.ErrInternal.Message() {
			t.Fatalf("body = %#v, want default internal template", rawMap)
		}
		if strings.Contains(errResp.Message, "password") {
			t.Fatalf("response leaked internal error: %q", errResp.Message)
		}
		rid := resp.Header.Get(httpx.HeaderRequestID)
		if rid == "" {
			t.Fatal("X-Request-ID is empty")
		}

		entries := mem.Entries()
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1", len(entries))
		}
		if entries[0].Level != slog.LevelError {
			t.Fatalf("log level = %v, want Error", entries[0].Level)
		}
		if entries[0].Attrs["request_id"] != rid {
			t.Fatalf("log request_id = %v, want %q", entries[0].Attrs["request_id"], rid)
		}
		if cause, _ := entries[0].Attrs["err.cause"].(string); !strings.Contains(cause, "password authentication failed") {
			t.Fatalf("log err.cause = %q, want original error", cause)
		}
		if stack, _ := entries[0].Attrs["err.stack"].(string); stack == "" {
			t.Fatal("log err.stack is empty, want non-empty stack trace")
		}
	})

	t.Run("CustomFallbackTemplate", func(t *testing.T) {
		t.Parallel()

		customInternal := errs.New("custom.internal_error", errs.Internal, "unexpected service error")
		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(
			httpx.WithLogger(logger),
			httpx.WithFallbackTemplate(customInternal),
		)

		srv := httptest.NewServer(eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errors.New("boom")
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		errResp, _ := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", resp.StatusCode)
		}
		if errResp.Code != "custom.internal_error" || errResp.Message != "unexpected service error" {
			t.Fatalf("errResp = %+v, want {Code:custom.internal_error Message:unexpected service error}", errResp)
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}
	})

	t.Run("CustomFallbackTemplateHonorsKindAndStatusOverride", func(t *testing.T) {
		t.Parallel()

		customUnavailable := errs.New("custom.unavailable", errs.Unavailable, "service temporarily unavailable")
		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(
			httpx.WithLogger(logger),
			httpx.WithFallbackTemplate(customUnavailable),
		)

		srv := httptest.NewServer(eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errors.New("db unreachable")
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		errResp, _ := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", resp.StatusCode)
		}
		if errResp.Code != "custom.unavailable" || errResp.Message != "service temporarily unavailable" {
			t.Fatalf("errResp = %+v, want {Code:custom.unavailable Message:service temporarily unavailable}", errResp)
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}

		ehOverride := httpx.NewErrorHandler(
			httpx.WithLogger(logger),
			httpx.WithFallbackTemplate(customUnavailable),
			httpx.WithStatusCode(errs.Unavailable, http.StatusBadGateway),
		)
		srvOverride := httptest.NewServer(ehOverride.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errors.New("upstream down")
		}))
		defer srvOverride.Close()

		resp, err = srvOverride.Client().Get(srvOverride.URL)
		if err != nil {
			t.Fatalf("GET override failed: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("overridden fallback status = %d, want 502", resp.StatusCode)
		}
	})
}

func TestRequestIDResolutionAndJSONIntegrationInHandle(t *testing.T) {
	t.Parallel()

	t.Run("PropagatesRequestIDFromRequestHeaderAndResponseHeader", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
		r := chi.NewRouter()
		r.Get("/from-req", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errs.New("request.invalid", errs.InvalidArgument, "bad input")
		}))
		r.Get("/from-resp", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			w.Header().Set(httpx.HeaderRequestID, "preset-resp-id")
			return errs.New("request.invalid", errs.InvalidArgument, "bad input")
		}))

		srv := httptest.NewServer(r)
		defer srv.Close()

		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/from-req", nil)
		req.Header.Set(httpx.HeaderRequestID, "client-req-123")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET /from-req failed: %v", err)
		}
		resp.Body.Close()
		if got := resp.Header.Get(httpx.HeaderRequestID); got != "client-req-123" {
			t.Fatalf("X-Request-ID = %q, want client-req-123", got)
		}

		resp, err = srv.Client().Get(srv.URL + "/from-resp")
		if err != nil {
			t.Fatalf("GET /from-resp failed: %v", err)
		}
		resp.Body.Close()
		if got := resp.Header.Get(httpx.HeaderRequestID); got != "preset-resp-id" {
			t.Fatalf("X-Request-ID = %q, want preset-resp-id", got)
		}

		entries := mem.Entries()
		if len(entries) != 2 {
			t.Fatalf("entries = %d, want 2", len(entries))
		}
		if entries[0].Attrs["request_id"] != "client-req-123" || entries[1].Attrs["request_id"] != "preset-resp-id" {
			t.Fatalf("logged request_ids = [%v, %v], want [client-req-123, preset-resp-id]",
				entries[0].Attrs["request_id"], entries[1].Attrs["request_id"])
		}
	})

	t.Run("WriteJSONAndDecodeJSONErrorsFlowCleanlyThroughHandle", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
		r := chi.NewRouter()
		r.Post("/decode", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			var payload struct {
				Name string `json:"name"`
			}
			if err := httpx.DecodeJSON(r, &payload); err != nil {
				return err
			}
			return httpx.WriteJSON(w, http.StatusOK, payload)
		}))
		r.Get("/bad-encode", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return httpx.WriteJSON(w, http.StatusOK, make(chan int))
		}))

		srv := httptest.NewServer(r)
		defer srv.Close()

		resp, err := srv.Client().Post(srv.URL+"/decode", "application/json", strings.NewReader("{bad"))
		if err != nil {
			t.Fatalf("POST /decode failed: %v", err)
		}
		errResp, _ := decodeErrorBody(t, resp)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || errResp.Code != "common.invalid_request_body" {
			t.Fatalf("POST /decode got status=%d resp=%+v, want 400", resp.StatusCode, errResp)
		}

		resp, err = srv.Client().Get(srv.URL + "/bad-encode")
		if err != nil {
			t.Fatalf("GET /bad-encode failed: %v", err)
		}
		errResp, _ = decodeErrorBody(t, resp)
		resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError || errResp.Code != httpx.ErrInternal.Code() {
			t.Fatalf("GET /bad-encode got status=%d resp=%+v, want 500", resp.StatusCode, errResp)
		}

		entries := mem.Entries()
		if len(entries) != 2 {
			t.Fatalf("entries = %d, want 2", len(entries))
		}
		if entries[0].Level != slog.LevelWarn {
			t.Fatalf("decode error log level = %v, want Warn", entries[0].Level)
		}
		if entries[1].Level != slog.LevelError {
			t.Fatalf("encode error log level = %v, want Error", entries[1].Level)
		}
	})
}

type passthroughWrapper struct {
	w http.ResponseWriter
}

func (p *passthroughWrapper) Header() http.Header         { return p.w.Header() }
func (p *passthroughWrapper) WriteHeader(code int)        { p.w.WriteHeader(code) }
func (p *passthroughWrapper) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *passthroughWrapper) Unwrap() http.ResponseWriter { return p.w }

func TestContextErrorsBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("UnwrappedContextCanceledNeverLogsError", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))

		type cancelObservation struct {
			headerWritten bool
			statusCode    int
		}
		started := make(chan struct{})
		obsCh := make(chan cancelObservation, 1)
		r := chi.NewRouter()
		waitHandler := eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			close(started)
			<-r.Context().Done()
			return r.Context().Err()
		})
		r.Get("/wait-cancel", func(w http.ResponseWriter, r *http.Request) {
			rw := httpx.WrapResponseWriter(w)
			waitHandler.ServeHTTP(rw, r)
			obsCh <- cancelObservation{
				headerWritten: rw.HeaderWritten(),
				statusCode:    rw.StatusCode(),
			}
		})
		r.Get("/direct-cancel", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return fmt.Errorf("downstream canceled: %w", context.Canceled)
		}))

		srv := httptest.NewServer(r)
		defer srv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/wait-cancel", nil)
		go func() {
			<-started
			cancel()
		}()
		cancelResp, err := srv.Client().Do(req)
		if cancelResp != nil {
			_ = cancelResp.Body.Close()
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("client error = %v, want context.Canceled", err)
		}
		obs := <-obsCh
		if obs.headerWritten || obs.statusCode != 0 {
			t.Fatalf("/wait-cancel wrote response on canceled request: headerWritten=%v status=%d", obs.headerWritten, obs.statusCode)
		}

		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelDebug {
			t.Fatalf("/wait-cancel entries = %+v, want 1 Debug log", entries)
		}
		if _, hasStatus := entries[0].Attrs["status"]; hasStatus {
			t.Fatalf("/wait-cancel log should not record fake HTTP status, got %+v", entries[0].Attrs)
		}

		mem.Reset()
		resp, err := srv.Client().Get(srv.URL + "/direct-cancel")
		if err != nil {
			t.Fatalf("GET /direct-cancel failed: %v", err)
		}
		errResp, rawMap := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("/direct-cancel status = %d, want 500", resp.StatusCode)
		}
		if len(rawMap) != 2 || errResp.Code != httpx.ErrInternal.Code() || errResp.Message != httpx.ErrInternal.Message() {
			t.Fatalf("/direct-cancel body = %#v, want fallback template {code:%q, message:%q}", rawMap, httpx.ErrInternal.Code(), httpx.ErrInternal.Message())
		}
		if strings.Contains(errResp.Message, "downstream") {
			t.Fatalf("/direct-cancel leaked internal detail: %q", errResp.Message)
		}
		rid := resp.Header.Get(httpx.HeaderRequestID)
		if rid == "" {
			t.Fatal("/direct-cancel X-Request-ID is empty")
		}

		entries = mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelDebug {
			t.Fatalf("/direct-cancel entries = %+v, want 1 Debug log", entries)
		}
		if entries[0].Attrs["request_id"] != rid {
			t.Fatalf("/direct-cancel log request_id = %v, want %q", entries[0].Attrs["request_id"], rid)
		}
	})

	t.Run("WrappedContextCanceledFollowsBusinessErrorKind", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
		errDownstream := errs.New("downstream.unavailable", errs.Unavailable, "downstream unavailable")

		srv := httptest.NewServer(eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errDownstream.Wrap(context.Canceled)
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		errResp, _ := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusServiceUnavailable || errResp.Code != "downstream.unavailable" {
			t.Fatalf("got status=%d resp=%+v, want 503/downstream.unavailable", resp.StatusCode, errResp)
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}
	})

	t.Run("UnwrappedDeadlineExceededMapsTo504AndRespectsOverride", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))

		srv := httptest.NewServer(eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return fmt.Errorf("rpc call: %w", context.DeadlineExceeded)
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		errResp, _ := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusGatewayTimeout {
			t.Fatalf("status = %d, want 504", resp.StatusCode)
		}
		if errResp.Code != "common.deadline_exceeded" || errResp.Message != httpx.ErrDeadlineExceeded.Message() {
			t.Fatalf("errResp = %+v, want ErrDeadlineExceeded", errResp)
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}

		memOverride, loggerOverride := newMemoryLogHandler()
		ehOverride := httpx.NewErrorHandler(
			httpx.WithLogger(loggerOverride),
			httpx.WithStatusCode(errs.DeadlineExceeded, http.StatusRequestTimeout),
		)
		srvOverride := httptest.NewServer(ehOverride.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return context.DeadlineExceeded
		}))
		defer srvOverride.Close()

		resp, err = srvOverride.Client().Get(srvOverride.URL)
		if err != nil {
			t.Fatalf("GET override failed: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestTimeout {
			t.Fatalf("overridden status = %d, want 408", resp.StatusCode)
		}
		entries = memOverride.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelWarn {
			t.Fatalf("overridden 408 entries = %+v, want 1 Warn log", entries)
		}
	})

	t.Run("WrappedDeadlineExceededFollowsBusinessErrorKind", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
		errUnavailable := errs.New("upstream.busy", errs.Unavailable, "upstream busy")

		srv := httptest.NewServer(eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errUnavailable.Wrap(context.DeadlineExceeded)
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		errResp, _ := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusServiceUnavailable || errResp.Code != "upstream.busy" {
			t.Fatalf("got status=%d resp=%+v, want 503/upstream.busy", resp.StatusCode, errResp)
		}
		if entries := mem.Entries(); len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}
	})
}

func TestHeaderAlreadyWrittenAndAbortHandlerBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("ErrorAfterHeaderWrittenLogsErrorWithStackWithoutOverwritingResponse", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
		errBiz := errs.New("resource.not_found", errs.NotFound, "late error")

		r := chi.NewRouter()
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rw := httpx.WrapResponseWriter(w)
				next.ServeHTTP(&passthroughWrapper{w: rw}, r)
			})
		})
		r.Get("/biz-after-write", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial-body"))
			return errBiz
		}))
		r.Get("/unknown-after-write", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			_, _ = w.Write([]byte("stream-chunk"))
			return errors.New("disk read failed")
		}))
		r.Get("/canceled-after-write", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			_, _ = w.Write([]byte("chunk"))
			return context.Canceled
		}))

		srv := httptest.NewServer(r)
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL + "/biz-after-write")
		if err != nil {
			t.Fatalf("GET /biz-after-write failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK || string(body) != "partial-body" {
			t.Fatalf("got status=%d body=%q, want 200/partial-body", resp.StatusCode, string(body))
		}

		entries := mem.Entries()
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1", len(entries))
		}
		if entries[0].Level != slog.LevelError {
			t.Fatalf("late error log level = %v, want Error", entries[0].Level)
		}
		if stack, _ := entries[0].Attrs["err.stack"].(string); stack == "" {
			t.Fatalf("late business error log missing err.stack: %+v", entries[0].Attrs)
		}

		mem.Reset()
		resp, err = srv.Client().Get(srv.URL + "/unknown-after-write")
		if err != nil {
			t.Fatalf("GET /unknown-after-write failed: %v", err)
		}
		body, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != "stream-chunk" {
			t.Fatalf("got status=%d body=%q, want 200/stream-chunk", resp.StatusCode, string(body))
		}
		entries = mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}
		if stack, _ := entries[0].Attrs["err.stack"].(string); stack == "" {
			t.Fatalf("late unknown error log missing err.stack: %+v", entries[0].Attrs)
		}
		if cause, _ := entries[0].Attrs["err.cause"].(string); !strings.Contains(cause, "disk read failed") {
			t.Fatalf("late unknown error log missing err.cause: %+v", entries[0].Attrs)
		}

		mem.Reset()
		resp, err = srv.Client().Get(srv.URL + "/canceled-after-write")
		if err != nil {
			t.Fatalf("GET /canceled-after-write failed: %v", err)
		}
		body, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != "chunk" {
			t.Fatalf("got status=%d body=%q, want 200/chunk", resp.StatusCode, string(body))
		}
		for _, entry := range mem.Entries() {
			if entry.Level >= slog.LevelError {
				t.Fatalf("late unwrapped context.Canceled logged Error: %+v", entry)
			}
		}
	})

	t.Run("ErrAbortHandlerRePanicsDirectly", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))

		var recovered any
		func() {
			defer func() {
				recovered = recover()
			}()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/abort", nil)
			eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
				_, _ = w.Write([]byte("partial"))
				return fmt.Errorf("stop now: %w", http.ErrAbortHandler)
			}).ServeHTTP(rec, req)
		}()

		if recovered != http.ErrAbortHandler {
			t.Fatalf("recovered panic = %v, want http.ErrAbortHandler", recovered)
		}
		if len(mem.Entries()) != 0 {
			t.Fatalf("ErrAbortHandler should not emit logs, got %+v", mem.Entries())
		}
	})
}

func TestPackageLevelHelpersAndConcurrency(t *testing.T) {
	t.Parallel()

	t.Run("HandlePanicsOnNilHandler", func(t *testing.T) {
		t.Parallel()
		defer func() {
			if recover() == nil {
				t.Fatal("Handle(nil) did not panic")
			}
		}()
		_ = httpx.Handle(nil)
	})

	t.Run("WriteErrorNilIsNoOp", func(t *testing.T) {
		t.Parallel()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		httpx.WriteError(rec, req, nil)
		if rec.Body.Len() != 0 || rec.Header().Get(httpx.HeaderRequestID) != "" {
			t.Fatalf("WriteError(nil) modified response: body=%q headers=%v", rec.Body.String(), rec.Header())
		}
	})

	t.Run("DirectWriteErrorWithWrapResponseWriterDoesNotAppendAfterJSONWrite", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
		errLate := errs.New("resource.late_failure", errs.Internal, "late failure")

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rw := httpx.WrapResponseWriter(w)
			_ = httpx.WriteJSON(rw, http.StatusOK, map[string]bool{"ok": true})
			eh.WriteError(rw, r, errLate)
		})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/direct", nil)
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var payload map[string]bool
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || !payload["ok"] {
			t.Fatalf("response body corrupted: %q (err=%v)", rec.Body.String(), err)
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}
		if stack, _ := entries[0].Attrs["err.stack"].(string); stack == "" {
			t.Fatalf("late error log missing err.stack: %+v", entries[0].Attrs)
		}
	})

	t.Run("PackageLevelHandleWorksWithChiAndConcurrentRequests", func(t *testing.T) {
		t.Parallel()

		errConflict := errs.New("resource.duplicate", errs.Conflict, "duplicate resource")
		r := chi.NewRouter()
		r.Get("/pkg-ok", httpx.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		}))
		r.Get("/pkg-err", httpx.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errConflict
		}))

		srv := httptest.NewServer(r)
		defer srv.Close()

		var wg sync.WaitGroup
		for i := range 16 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				path := "/pkg-ok"
				wantStatus := http.StatusOK
				if idx%2 == 1 {
					path = "/pkg-err"
					wantStatus = http.StatusConflict
				}
				resp, err := srv.Client().Get(srv.URL + path)
				if err != nil {
					t.Errorf("request %d failed: %v", idx, err)
					return
				}
				defer resp.Body.Close()
				_, _ = io.ReadAll(resp.Body)
				if resp.StatusCode != wantStatus {
					t.Errorf("request %d status = %d, want %d", idx, resp.StatusCode, wantStatus)
				}
			}(i)
		}
		wg.Wait()
	})
}
