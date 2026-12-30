package httpx_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/yuqianzhong/quay/errs"
	"github.com/yuqianzhong/quay/httpx"
)

func TestRecovererMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("PanicBeforeHeaderWrittenReturnsSafe500AndLogsErrorWithStack", func(t *testing.T) {
		t.Parallel()

		errBizNotFound := errs.New("order.not_found", errs.NotFound, "should not expose on panic")
		cases := []struct {
			name       string
			panicValue any
			wantSubstr string
		}{
			{name: "StringPanic", panicValue: "secret-db-password-crash", wantSubstr: "secret-db-password-crash"},
			{name: "BusinessErrorPanic", panicValue: errBizNotFound, wantSubstr: "order.not_found"},
			{name: "ContextCanceledPanic", panicValue: context.Canceled, wantSubstr: "context canceled"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				mem, logger := newMemoryLogHandler()
				r := chi.NewRouter()
				r.Use(httpx.RequestID())
				r.Use(httpx.TrustedProxyIP())
				r.Use(httpx.Recoverer(httpx.WithRecovererLogger(logger)))
				r.Get("/panic", func(w http.ResponseWriter, r *http.Request) {
					panic(tc.panicValue)
				})

				srv := httptest.NewServer(r)
				defer srv.Close()

				req, _ := http.NewRequest(http.MethodGet, srv.URL+"/panic", nil)
				req.Header.Set(httpx.HeaderRequestID, "req-panic-001")
				resp, err := srv.Client().Do(req)
				if err != nil {
					t.Fatalf("GET /panic failed: %v", err)
				}
				errResp, rawMap := decodeErrorBody(t, resp)
				resp.Body.Close()

				if resp.StatusCode != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500", resp.StatusCode)
				}
				if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
					t.Fatalf("Content-Type = %q, want application/json", ct)
				}
				if got := resp.Header.Get(httpx.HeaderRequestID); got != "req-panic-001" {
					t.Fatalf("X-Request-ID = %q, want req-panic-001", got)
				}
				if len(rawMap) != 2 || errResp.Code != httpx.ErrInternal.Code() || errResp.Message != httpx.ErrInternal.Message() {
					t.Fatalf("body = %#v, want default ErrInternal", rawMap)
				}
				if strings.Contains(errResp.Message, "secret-db-password") {
					t.Fatalf("response leaked panic secret: %q", errResp.Message)
				}

				entries := mem.Entries()
				if len(entries) != 1 {
					t.Fatalf("entries = %d, want 1 (%+v)", len(entries), entries)
				}
				if entries[0].Level != slog.LevelError {
					t.Fatalf("log level = %v, want Error", entries[0].Level)
				}
				if entries[0].Attrs["request_id"] != "req-panic-001" {
					t.Fatalf("log request_id = %v, want req-panic-001", entries[0].Attrs["request_id"])
				}
				if ip, _ := entries[0].Attrs["client_ip"].(string); ip == "" {
					t.Fatalf("log client_ip is empty: %+v", entries[0].Attrs)
				}
				if cause, _ := entries[0].Attrs["err.cause"].(string); !strings.Contains(cause, tc.wantSubstr) {
					t.Fatalf("log err.cause = %q, want to contain %q", cause, tc.wantSubstr)
				}
				if stack, _ := entries[0].Attrs["err.stack"].(string); stack == "" {
					t.Fatalf("log err.stack is empty: %+v", entries[0].Attrs)
				}
			})
		}
	})

	t.Run("CustomErrorHandlerFallbackTemplateUsedOnPanic", func(t *testing.T) {
		t.Parallel()

		customInternal := errs.New("custom.internal_error", errs.Internal, "custom safe 500")
		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(
			httpx.WithLogger(logger),
			httpx.WithFallbackTemplate(customInternal),
		)

		r := chi.NewRouter()
		r.Use(httpx.Recoverer(httpx.WithRecovererErrorHandler(eh)))
		r.Get("/panic", func(w http.ResponseWriter, r *http.Request) {
			panic("boom")
		})

		srv := httptest.NewServer(r)
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL + "/panic")
		if err != nil {
			t.Fatalf("GET /panic failed: %v", err)
		}
		errResp, _ := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", resp.StatusCode)
		}
		if errResp.Code != "custom.internal_error" || errResp.Message != "custom safe 500" {
			t.Fatalf("errResp = %+v, want {Code:custom.internal_error Message:custom safe 500}", errResp)
		}
		if entries := mem.Entries(); len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}
	})

	t.Run("CustomStatusCodeAndFallbackKindRespectedOnPanic", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name       string
			ehOpts     []httpx.ErrorOption
			wantStatus int
			wantCode   string
			wantMsg    string
		}{
			{
				name: "WithStatusCodeOverrideForInternal",
				ehOpts: []httpx.ErrorOption{
					httpx.WithStatusCode(errs.Internal, http.StatusServiceUnavailable),
				},
				wantStatus: http.StatusServiceUnavailable,
				wantCode:   httpx.ErrInternal.Code(),
				wantMsg:    httpx.ErrInternal.Message(),
			},
			{
				name: "WithFallbackTemplateUsingNonInternalKind",
				ehOpts: []httpx.ErrorOption{
					httpx.WithFallbackTemplate(errs.New("custom.unavailable", errs.Unavailable, "service temporarily unavailable")),
				},
				wantStatus: http.StatusServiceUnavailable,
				wantCode:   "custom.unavailable",
				wantMsg:    "service temporarily unavailable",
			},
			{
				name: "WithFallbackTemplateAndCustomStatusOverride",
				ehOpts: []httpx.ErrorOption{
					httpx.WithFallbackTemplate(errs.New("custom.gateway_failure", errs.Unavailable, "gateway failure")),
					httpx.WithStatusCode(errs.Unavailable, http.StatusBadGateway),
				},
				wantStatus: http.StatusBadGateway,
				wantCode:   "custom.gateway_failure",
				wantMsg:    "gateway failure",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				mem, logger := newMemoryLogHandler()
				eh := httpx.NewErrorHandler(tc.ehOpts...)

				r := chi.NewRouter()
				r.Use(httpx.Recoverer(
					httpx.WithRecovererErrorHandler(eh),
					httpx.WithRecovererLogger(logger),
				))
				r.Get("/panic", func(w http.ResponseWriter, r *http.Request) {
					panic("boom-override")
				})

				srv := httptest.NewServer(r)
				defer srv.Close()

				resp, err := srv.Client().Get(srv.URL + "/panic")
				if err != nil {
					t.Fatalf("GET /panic failed: %v", err)
				}
				errResp, _ := decodeErrorBody(t, resp)
				resp.Body.Close()

				if resp.StatusCode != tc.wantStatus {
					t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
				}
				if errResp.Code != tc.wantCode || errResp.Message != tc.wantMsg {
					t.Fatalf("errResp = %+v, want {Code:%q Message:%q}", errResp, tc.wantCode, tc.wantMsg)
				}
				entries := mem.Entries()
				if len(entries) != 1 || entries[0].Level != slog.LevelError {
					t.Fatalf("entries = %+v, want 1 Error log", entries)
				}
				if gotStatus, _ := entries[0].Attrs["status"].(int64); int(gotStatus) != tc.wantStatus {
					t.Fatalf("logged status = %v, want %d", entries[0].Attrs["status"], tc.wantStatus)
				}
			})
		}
	})

	t.Run("PanicAfterHeaderWrittenLogsErrorWithStackAndAbortsStream", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Use(httpx.Recoverer(httpx.WithRecovererLogger(logger)))
		r.Get("/partial", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial-stream"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			panic("boom-mid-stream")
		})

		srv := httptest.NewServer(r)
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL + "/partial")
		if err != nil {
			t.Fatalf("GET /partial failed before reading body: %v", err)
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK || string(body) != "partial-stream" {
			t.Fatalf("got status=%d body=%q, want 200/partial-stream", resp.StatusCode, string(body))
		}
		if readErr == nil {
			t.Fatal("reading truncated stream returned nil error, want aborted stream error")
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Level != slog.LevelError {
			t.Fatalf("entries = %+v, want 1 Error log", entries)
		}
		if stack, _ := entries[0].Attrs["err.stack"].(string); stack == "" {
			t.Fatalf("late panic log missing err.stack: %+v", entries[0].Attrs)
		}
		if cause, _ := entries[0].Attrs["err.cause"].(string); !strings.Contains(cause, "boom-mid-stream") {
			t.Fatalf("late panic log err.cause = %q, want boom-mid-stream", cause)
		}

		directMem, directLogger := newMemoryLogHandler()
		h := httpx.Recoverer(httpx.WithRecovererLogger(directLogger))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("chunk"))
			panic("boom-direct-abort")
		}))

		var recovered any
		func() {
			defer func() {
				recovered = recover()
			}()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/partial", nil)
			h.ServeHTTP(rec, req)
		}()

		if recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
		if len(directMem.Entries()) != 1 || directMem.Entries()[0].Level != slog.LevelError {
			t.Fatalf("direct panic entries = %+v, want 1 Error log", directMem.Entries())
		}
	})

	t.Run("ErrAbortHandlerRePanicsDirectlyWithoutLogging", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name string
			val  any
		}{
			{name: "DirectErrAbortHandler", val: http.ErrAbortHandler},
			{name: "WrappedErrAbortHandler", val: fmt.Errorf("abort stream: %w", http.ErrAbortHandler)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				mem, logger := newMemoryLogHandler()
				h := httpx.Recoverer(httpx.WithRecovererLogger(logger))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					panic(tc.val)
				}))

				var recovered any
				func() {
					defer func() {
						recovered = recover()
					}()
					rec := httptest.NewRecorder()
					req := httptest.NewRequest(http.MethodGet, "/abort", nil)
					h.ServeHTTP(rec, req)
				}()

				if recovered != http.ErrAbortHandler {
					t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
				}
				if len(mem.Entries()) != 0 {
					t.Fatalf("ErrAbortHandler should not emit logs, got %+v", mem.Entries())
				}
			})
		}
	})
}
