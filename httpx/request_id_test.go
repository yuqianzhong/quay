package httpx_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/yuqianzhong/quay/errs"
	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/log"
)

func isLowerHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func TestRequestIDMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("PropagatesValidInboundRequestIDUpTo128Chars", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Use(httpx.RequestID())
		r.Get("/ping", func(w http.ResponseWriter, r *http.Request) {
			ctxID := log.RequestIDFromContext(r.Context())
			logger.InfoContext(r.Context(), "handler executed")
			_, _ = w.Write([]byte(ctxID))
		})

		srv := httptest.NewServer(r)
		defer srv.Close()

		validIDs := []string{
			"req_A-Z.0-9",
			strings.Repeat("aB0._-", 21) + "xy",
		}
		for _, wantID := range validIDs {
			mem.Reset()
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/ping", nil)
			req.Header.Set(httpx.HeaderRequestID, wantID)
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("GET failed: %v", err)
			}
			resp.Body.Close()

			if got := resp.Header.Get(httpx.HeaderRequestID); got != wantID {
				t.Fatalf("response X-Request-ID = %q, want %q", got, wantID)
			}
			entries := mem.Entries()
			if len(entries) != 1 || entries[0].Attrs["request_id"] != wantID {
				t.Fatalf("log entries = %+v, want request_id=%q", entries, wantID)
			}
		}
	})

	t.Run("Generates32CharLowercaseHexWhenMissingOrInvalid", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Use(httpx.RequestID())
		r.Get("/ping", func(w http.ResponseWriter, r *http.Request) {
			logger.InfoContext(r.Context(), "handled")
			w.WriteHeader(http.StatusOK)
		})

		srv := httptest.NewServer(r)
		defer srv.Close()

		invalidInputs := []string{
			"",
			"   ",
			strings.Repeat("a", 129),
			"bad id",
			"bad/id",
			"bad;id",
			"bad:id",
			`bad"id`,
			"请求123",
		}

		seen := make(map[string]struct{}, len(invalidInputs))
		for _, raw := range invalidInputs {
			mem.Reset()
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/ping", nil)
			if raw != "" {
				req.Header.Set(httpx.HeaderRequestID, raw)
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("GET (input=%q) failed: %v", raw, err)
			}
			resp.Body.Close()

			got := resp.Header.Get(httpx.HeaderRequestID)
			if !isLowerHex32(got) {
				t.Fatalf("input=%q: generated X-Request-ID = %q, want 32-char lowercase hex", raw, got)
			}
			if _, dup := seen[got]; dup {
				t.Fatalf("duplicate generated request ID %q", got)
			}
			seen[got] = struct{}{}

			entries := mem.Entries()
			if len(entries) != 1 || entries[0].Attrs["request_id"] != got {
				t.Fatalf("input=%q: log entries = %+v, want request_id=%q", raw, entries, got)
			}
		}
	})

	t.Run("IgnoreInboundAlwaysRegenerates", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Use(httpx.RequestID(httpx.WithIgnoreInboundRequestID(true)))
		r.Get("/ping", func(w http.ResponseWriter, r *http.Request) {
			logger.InfoContext(r.Context(), "handled")
			w.WriteHeader(http.StatusOK)
		})

		srv := httptest.NewServer(r)
		defer srv.Close()

		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/ping", nil)
		req.Header.Set(httpx.HeaderRequestID, "valid-client-id-123")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		resp.Body.Close()

		got := resp.Header.Get(httpx.HeaderRequestID)
		if got == "valid-client-id-123" || !isLowerHex32(got) {
			t.Fatalf("X-Request-ID = %q, want regenerated 32-char lowercase hex", got)
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Attrs["request_id"] != got {
			t.Fatalf("log entries = %+v, want request_id=%q", entries, got)
		}
	})

	t.Run("ErrorHandlerAlsoEnforcesStrictCharsetWithoutMiddleware", func(t *testing.T) {
		t.Parallel()

		_, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
		srv := httptest.NewServer(eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errs.New("request.invalid", errs.InvalidArgument, "bad")
		}))
		defer srv.Close()

		req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
		req.Header.Set(httpx.HeaderRequestID, "evil;inject/chars")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		resp.Body.Close()

		got := resp.Header.Get(httpx.HeaderRequestID)
		if got == "evil;inject/chars" || !isLowerHex32(got) {
			t.Fatalf("ErrorHandler X-Request-ID = %q, want regenerated 32-char lowercase hex", got)
		}
	})
}
