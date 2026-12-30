package httpx_test

import (
	"encoding/json/v2"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/yuqianzhong/quay/httpx"
)

func TestAccessLogMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("RecordsFixedFieldsAndNeverLogsQueryBodyAuthorizationOrCookie", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Use(httpx.RequestID())
		r.Use(httpx.TrustedProxyIP())
		r.Use(httpx.AccessLog(httpx.WithAccessLogLogger(logger)))
		r.Post("/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"42"}`))
		})

		srv := httptest.NewServer(r)
		defer srv.Close()

		req, _ := http.NewRequest(
			http.MethodPost,
			srv.URL+"/orders/42?token=secret-query-token&debug=1",
			strings.NewReader(`{"password":"super-secret-body"}`),
		)
		req.Header.Set(httpx.HeaderRequestID, "req-access-001")
		req.Header.Set("Authorization", "Bearer super-secret-bearer")
		req.Header.Set("Cookie", "session=super-secret-cookie")

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST failed: %v", err)
		}
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()

		entries := mem.Entries()
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1 (%+v)", len(entries), entries)
		}
		e := entries[0]
		if e.Level != slog.LevelInfo {
			t.Fatalf("level = %v, want Info", e.Level)
		}
		if e.Attrs["method"] != http.MethodPost {
			t.Fatalf("method = %v, want POST", e.Attrs["method"])
		}
		if e.Attrs["path"] != "/orders/42" {
			t.Fatalf("path = %v, want /orders/42", e.Attrs["path"])
		}
		if e.Attrs["route"] != "/orders/{id}" {
			t.Fatalf("route = %v, want /orders/{id}", e.Attrs["route"])
		}
		if e.Attrs["status"] != int64(http.StatusCreated) {
			t.Fatalf("status = %v, want 201", e.Attrs["status"])
		}
		if e.Attrs["bytes"] != int64(len(`{"id":"42"}`)) {
			t.Fatalf("bytes = %v, want %d", e.Attrs["bytes"], len(`{"id":"42"}`))
		}
		dur, ok := e.Attrs["duration_ms"].(float64)
		if !ok || dur < 0 {
			t.Fatalf("duration_ms = %#v, want non-negative float64", e.Attrs["duration_ms"])
		}
		if e.Attrs["request_id"] != "req-access-001" {
			t.Fatalf("request_id = %v, want req-access-001", e.Attrs["request_id"])
		}
		if ip, _ := e.Attrs["client_ip"].(string); ip == "" {
			t.Fatalf("client_ip is empty: %+v", e.Attrs)
		}

		serialized, err := json.Marshal(e.Attrs)
		if err != nil {
			t.Fatalf("marshal access log attributes: %v", err)
		}
		dump := strings.ToLower(string(serialized))
		for _, forbidden := range []string{
			"secret-query-token",
			"super-secret-bearer",
			"super-secret-cookie",
			"super-secret-body",
			"authorization",
			"cookie",
		} {
			if strings.Contains(dump, forbidden) {
				t.Fatalf("access log leaked %q: %s", forbidden, string(serialized))
			}
		}
	})

	t.Run("CapturesChiRoutePatternWhenWrappingRouterExternally", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Get("/items/{sku}", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		})
		r.Get("/empty", func(w http.ResponseWriter, r *http.Request) {})
		r.Get("/fail", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		})

		wrapped := httpx.AccessLog(httpx.WithAccessLogLogger(logger))(r)
		srv := httptest.NewServer(wrapped)
		defer srv.Close()

		for _, tc := range []struct {
			path       string
			wantRoute  string
			wantStatus int64
			wantLevel  slog.Level
		}{
			{path: "/items/abc", wantRoute: "/items/{sku}", wantStatus: 200, wantLevel: slog.LevelInfo},
			{path: "/empty", wantRoute: "/empty", wantStatus: 200, wantLevel: slog.LevelInfo},
			{path: "/missing", wantRoute: "", wantStatus: 404, wantLevel: slog.LevelWarn},
			{path: "/fail", wantRoute: "/fail", wantStatus: 500, wantLevel: slog.LevelError},
		} {
			mem.Reset()
			resp, err := srv.Client().Get(srv.URL + tc.path)
			if err != nil {
				t.Fatalf("GET %s failed: %v", tc.path, err)
			}
			_, _ = io.ReadAll(resp.Body)
			resp.Body.Close()

			entries := mem.Entries()
			if len(entries) != 1 {
				t.Fatalf("GET %s: entries = %d, want 1", tc.path, len(entries))
			}
			if entries[0].Level != tc.wantLevel {
				t.Fatalf("GET %s: level = %v, want %v", tc.path, entries[0].Level, tc.wantLevel)
			}
			if entries[0].Attrs["route"] != tc.wantRoute {
				t.Fatalf("GET %s: route = %q, want %q", tc.path, entries[0].Attrs["route"], tc.wantRoute)
			}
			if entries[0].Attrs["status"] != tc.wantStatus {
				t.Fatalf("GET %s: status = %v, want %d", tc.path, entries[0].Attrs["status"], tc.wantStatus)
			}
		}
	})

	t.Run("SkipPathsAndStreamingCompatibility", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		type streamObs struct {
			hasUnwrap   bool
			isFlusher   bool
			flushErr    error
			deadlineErr error
		}
		obsCh := make(chan streamObs, 1)

		r := chi.NewRouter()
		r.Use(httpx.AccessLog(
			httpx.WithAccessLogLogger(logger),
			httpx.WithAccessLogSkipPaths(httpx.HealthzPath),
		))
		r.Get(httpx.HealthzPath, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		})
		r.Get("/stream", func(w http.ResponseWriter, r *http.Request) {
			var obs streamObs
			_, obs.hasUnwrap = w.(interface{ Unwrap() http.ResponseWriter })
			flusher, ok := w.(http.Flusher)
			obs.isFlusher = ok
			rc := http.NewResponseController(w)
			obs.deadlineErr = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = w.Write([]byte("chunk1"))
			if ok {
				flusher.Flush()
			}
			obs.flushErr = rc.Flush()
			obsCh <- obs
		})

		srv := httptest.NewServer(r)
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL + httpx.HealthzPath)
		if err != nil {
			t.Fatalf("GET /healthz failed: %v", err)
		}
		resp.Body.Close()
		if len(mem.Entries()) != 0 {
			t.Fatalf("skipped /healthz logged %+v, want 0 entries", mem.Entries())
		}

		resp, err = srv.Client().Get(srv.URL + "/stream")
		if err != nil {
			t.Fatalf("GET /stream failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		obs := <-obsCh
		if string(body) != "chunk1" {
			t.Fatalf("body = %q, want chunk1", string(body))
		}
		if !obs.hasUnwrap || !obs.isFlusher {
			t.Fatalf("streaming interface support = (unwrap=%v, flusher=%v), want both true", obs.hasUnwrap, obs.isFlusher)
		}
		if obs.flushErr != nil || obs.deadlineErr != nil {
			t.Fatalf("ResponseController errors = (flush=%v, deadline=%v), want nil", obs.flushErr, obs.deadlineErr)
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Attrs["bytes"] != int64(len("chunk1")) {
			t.Fatalf("stream access log = %+v, want 1 entry with bytes=6", entries)
		}
	})

	t.Run("DoesNotInjectNilRoutesContextWhenWrappingPlainHandlerAroundChi", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Use(middleware.GetHead)
		r.Get("/items/{id}", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		})

		plainWrapper := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			r.ServeHTTP(w, req)
		})
		wrapped := httpx.AccessLog(httpx.WithAccessLogLogger(logger))(plainWrapper)

		srv := httptest.NewServer(wrapped)
		defer srv.Close()

		resp, err := srv.Client().Head(srv.URL + "/items/42")
		if err != nil {
			t.Fatalf("HEAD /items/42 failed: %v", err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("HEAD /items/42 status = %d, want 200", resp.StatusCode)
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Attrs["status"] != int64(http.StatusOK) {
			t.Fatalf("access log entries = %+v, want 1 entry with status 200", entries)
		}
	})

	t.Run("FallsBackToRequestPatternForStdlibServeMux", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		mux := http.NewServeMux()
		mux.HandleFunc("GET /widgets/{id}", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})

		wrapped := httpx.AccessLog(httpx.WithAccessLogLogger(logger))(mux)
		srv := httptest.NewServer(wrapped)
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL + "/widgets/9")
		if err != nil {
			t.Fatalf("GET /widgets/9 failed: %v", err)
		}
		resp.Body.Close()

		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Attrs["route"] != "GET /widgets/{id}" {
			t.Fatalf("access log entries = %+v, want route %q", entries, "GET /widgets/{id}")
		}
	})
}
