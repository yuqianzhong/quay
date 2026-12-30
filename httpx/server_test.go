package httpx_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/yuqianzhong/quay/errs"
	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/log"
)

func TestDefaultMiddlewareChainOrder(t *testing.T) {
	t.Parallel()

	t.Run("DefaultMiddlewaresStrictOrderRequestIDTrustedProxyAccessLogRecoverer", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		opts := httpx.NewServerOptions()
		opts.TrustedProxies = []string{"10.0.0.0/8"}

		mws, err := httpx.DefaultMiddlewares(opts, httpx.WithServerLogger(logger))
		if err != nil {
			t.Fatalf("DefaultMiddlewares failed: %v", err)
		}
		if len(mws) != 4 {
			t.Fatalf("len(DefaultMiddlewares) = %d, want 4", len(mws))
		}

		var (
			stage1ReqID    string
			stage1ClientIP string
			stage2ReqID    string
			stage2ClientIP string
			stage2Wrapped  bool
			stage3Wrapped  bool
			handlerReqID   string
			handlerIP      string
		)

		var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlerReqID = log.RequestIDFromContext(r.Context())
			handlerIP = log.ClientIPFromContext(r.Context())
			panic("boom-in-handler")
		})
		h = mws[3](h)
		h = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, stage3Wrapped = w.(*httpx.ResponseWriter)
				next.ServeHTTP(w, r)
			})
		}(h)
		h = mws[2](h)
		h = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stage2ReqID = log.RequestIDFromContext(r.Context())
				stage2ClientIP = log.ClientIPFromContext(r.Context())
				_, stage2Wrapped = w.(*httpx.ResponseWriter)
				next.ServeHTTP(w, r)
			})
		}(h)
		h = mws[1](h)
		h = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stage1ReqID = log.RequestIDFromContext(r.Context())
				stage1ClientIP = log.ClientIPFromContext(r.Context())
				next.ServeHTTP(w, r)
			})
		}(h)
		h = mws[0](h)

		req := httptest.NewRequest(http.MethodGet, "/boom", nil)
		req.RemoteAddr = "10.0.0.5:12345"
		req.Header.Set(httpx.HeaderRequestID, "req-order-001")
		req.Header.Set("X-Forwarded-For", "203.0.113.42")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if stage1ReqID != "req-order-001" || stage1ClientIP != "" {
			t.Fatalf("after RequestID: reqID=%q clientIP=%q, want req-order-001 / empty", stage1ReqID, stage1ClientIP)
		}
		if stage2ReqID != "req-order-001" || stage2ClientIP != "203.0.113.42" || stage2Wrapped {
			t.Fatalf("after TrustedProxyIP: reqID=%q clientIP=%q wrapped=%v, want req-order-001 / 203.0.113.42 / false",
				stage2ReqID, stage2ClientIP, stage2Wrapped)
		}
		if !stage3Wrapped {
			t.Fatal("after AccessLog: ResponseWriter was not wrapped")
		}
		if handlerReqID != "req-order-001" || handlerIP != "203.0.113.42" {
			t.Fatalf("in handler: reqID=%q clientIP=%q", handlerReqID, handlerIP)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}

		entries := mem.Entries()
		if len(entries) != 2 {
			t.Fatalf("entries = %d, want 2 (Recoverer then AccessLog): %+v", len(entries), entries)
		}
		if entries[0].Level != slog.LevelError || entries[0].Attrs["err.stack"] == "" {
			t.Fatalf("entries[0] (Recoverer) = %+v, want Error with stack", entries[0])
		}
		if entries[0].Attrs["request_id"] != "req-order-001" || entries[0].Attrs["client_ip"] != "203.0.113.42" {
			t.Fatalf("entries[0] context attrs = %+v", entries[0].Attrs)
		}
		if entries[1].Level != slog.LevelError || entries[1].Attrs["status"] != int64(500) {
			t.Fatalf("entries[1] (AccessLog) = %+v, want Error with status 500", entries[1])
		}
		if entries[1].Attrs["request_id"] != "req-order-001" || entries[1].Attrs["client_ip"] != "203.0.113.42" {
			t.Fatalf("entries[1] context attrs = %+v", entries[1].Attrs)
		}
	})

	t.Run("ServerAssemblesFullChainWithChiRouter", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		opts := httpx.NewServerOptions()
		opts.TrustedProxies = []string{"127.0.0.0/8", "::1/128"}

		r := chi.NewRouter()
		r.Get("/users/{id}", func(w http.ResponseWriter, r *http.Request) {
			logger.InfoContext(r.Context(), "business handler")
			_ = httpx.WriteJSON(w, http.StatusOK, map[string]string{
				"id":         chi.URLParam(r, "id"),
				"request_id": log.RequestIDFromContext(r.Context()),
				"client_ip":  log.ClientIPFromContext(r.Context()),
			})
		})

		srv, err := httpx.NewServer(opts, r, httpx.WithServerLogger(logger))
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}

		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()

		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/users/7?secret=1", nil)
		req.Header.Set(httpx.HeaderRequestID, "req-srv-001")
		req.Header.Set("X-Forwarded-For", "198.51.100.12, 127.0.0.1")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("GET /users/7 failed: %v", err)
		}
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if got := resp.Header.Get(httpx.HeaderRequestID); got != "req-srv-001" {
			t.Fatalf("X-Request-ID = %q, want req-srv-001", got)
		}

		entries := mem.Entries()
		if len(entries) != 2 {
			t.Fatalf("entries = %d, want 2 (business log + access log): %+v", len(entries), entries)
		}
		if entries[0].Message != "business handler" ||
			entries[0].Attrs["request_id"] != "req-srv-001" ||
			entries[0].Attrs["client_ip"] != "198.51.100.12" {
			t.Fatalf("business log = %+v", entries[0])
		}
		if entries[1].Attrs["route"] != "/users/{id}" ||
			entries[1].Attrs["path"] != "/users/7" ||
			entries[1].Attrs["request_id"] != "req-srv-001" ||
			entries[1].Attrs["client_ip"] != "198.51.100.12" {
			t.Fatalf("access log = %+v", entries[1])
		}
	})

	t.Run("ServerSupportsChiGetHeadDirectlyAndWhenWrappedByPlainHandler", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name      string
			wrap      bool
			wantRoute string
		}{
			{name: "DirectChiRouter", wrap: false, wantRoute: "/docs/{id}"},
			{name: "PlainHandlerWrappingChi", wrap: true, wantRoute: ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				mem, logger := newMemoryLogHandler()
				r := chi.NewRouter()
				r.Use(middleware.GetHead)
				r.Get("/docs/{id}", func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte("doc"))
				})

				var h http.Handler = r
				if tc.wrap {
					h = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
						r.ServeHTTP(w, req)
					})
				}

				srv, err := httpx.NewServer(httpx.NewServerOptions(), h, httpx.WithServerLogger(logger))
				if err != nil {
					t.Fatalf("NewServer failed: %v", err)
				}
				ts := httptest.NewServer(srv.Handler())
				defer ts.Close()

				resp, err := ts.Client().Head(ts.URL + "/docs/12")
				if err != nil {
					t.Fatalf("HEAD /docs/12 failed: %v", err)
				}
				resp.Body.Close()

				if resp.StatusCode != http.StatusOK {
					t.Fatalf("HEAD /docs/12 status = %d, want 200", resp.StatusCode)
				}
				entries := mem.Entries()
				if len(entries) != 1 || entries[0].Attrs["status"] != int64(http.StatusOK) || entries[0].Attrs["route"] != tc.wantRoute {
					t.Fatalf("access log = %+v, want status=200 route=%q", entries, tc.wantRoute)
				}
			})
		}
	})

	t.Run("NewServerValidatesInputs", func(t *testing.T) {
		t.Parallel()

		if _, err := httpx.NewServer(httpx.NewServerOptions(), nil); err == nil {
			t.Fatal("NewServer with nil handler = nil, want error")
		}
		badOpts := httpx.NewServerOptions()
		badOpts.Addr = ""
		if _, err := httpx.NewServer(badOpts, http.NotFoundHandler()); err == nil {
			t.Fatal("NewServer with invalid options = nil, want error")
		}
	})
}

func TestServerHealthzProbe(t *testing.T) {
	t.Parallel()

	t.Run("DefaultReturns200AndSkipsAccessLog", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Get("/api", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("api"))
		})

		srv, err := httpx.NewServer(httpx.NewServerOptions(), r, httpx.WithServerLogger(logger))
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}

		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()

		resp, err := ts.Client().Get(ts.URL + httpx.HealthzPath)
		if err != nil {
			t.Fatalf("GET /healthz failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK || string(body) != "ok" {
			t.Fatalf("GET /healthz = (%d, %q), want (200, %q)", resp.StatusCode, string(body), "ok")
		}
		if resp.Header.Get(httpx.HeaderRequestID) == "" {
			t.Fatal("GET /healthz missing X-Request-ID header")
		}
		if len(mem.Entries()) != 0 {
			t.Fatalf("GET /healthz logged %+v, want 0 access logs by default", mem.Entries())
		}

		headResp, err := ts.Client().Head(ts.URL + httpx.HealthzPath)
		if err != nil {
			t.Fatalf("HEAD /healthz failed: %v", err)
		}
		headResp.Body.Close()
		if headResp.StatusCode != http.StatusOK {
			t.Fatalf("HEAD /healthz status = %d, want 200", headResp.StatusCode)
		}
		if len(mem.Entries()) != 0 {
			t.Fatalf("HEAD /healthz logged %+v, want 0 access logs by default", mem.Entries())
		}

		postResp, err := ts.Client().Post(ts.URL+httpx.HealthzPath, "text/plain", nil)
		if err != nil {
			t.Fatalf("POST /healthz failed: %v", err)
		}
		postResp.Body.Close()
		if postResp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("POST /healthz status = %d, want 405", postResp.StatusCode)
		}
		if allow := postResp.Header.Get("Allow"); !strings.Contains(allow, "GET") {
			t.Fatalf("POST /healthz Allow header = %q, want GET, HEAD", allow)
		}

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, httpx.HealthzPath, nil)
		httpx.HealthzHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
			t.Fatalf("HealthzHandler() = (%d, %q), want (200, ok)", rec.Code, rec.Body.String())
		}
	})

	t.Run("EnableHealthzLogEmitsAccessLog", func(t *testing.T) {
		t.Parallel()

		mem, logger := newMemoryLogHandler()
		opts := httpx.NewServerOptions()
		opts.EnableHealthzLog = true

		srv, err := httpx.NewServer(opts, chi.NewRouter(), httpx.WithServerLogger(logger))
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}

		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()

		resp, err := ts.Client().Get(ts.URL + httpx.HealthzPath)
		if err != nil {
			t.Fatalf("GET /healthz failed: %v", err)
		}
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		entries := mem.Entries()
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1 (%+v)", len(entries), entries)
		}
		if entries[0].Attrs["path"] != httpx.HealthzPath ||
			entries[0].Attrs["route"] != httpx.HealthzPath ||
			entries[0].Attrs["status"] != int64(http.StatusOK) {
			t.Fatalf("healthz access log = %+v", entries[0].Attrs)
		}
	})
}

func TestServerRunAndGracefulShutdown(t *testing.T) {
	t.Parallel()

	t.Run("RunOnLoopbackCompletesInFlightRequestDuringGracefulShutdown", func(t *testing.T) {
		t.Parallel()

		inFlightStarted := make(chan struct{})
		releaseInFlight := make(chan struct{})

		r := chi.NewRouter()
		r.Get("/slow", func(w http.ResponseWriter, r *http.Request) {
			close(inFlightStarted)
			<-releaseInFlight
			_ = httpx.WriteJSON(w, http.StatusOK, map[string]string{"done": "yes"})
		})

		opts := httpx.NewServerOptions()
		opts.Addr = "127.0.0.1:0"
		opts.ShutdownTimeout = 2 * time.Second

		_, logger := newMemoryLogHandler()
		srv, err := httpx.NewServer(opts, r, httpx.WithServerLogger(logger))
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		runErrCh := make(chan error, 1)
		go func() {
			runErrCh <- srv.Run(ctx)
		}()

		var boundAddr string
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			addr := srv.Addr()
			if addr != "" && addr != "127.0.0.1:0" {
				boundAddr = addr
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if boundAddr == "" {
			t.Fatal("server did not bind to an ephemeral loopback port in time")
		}

		client := &http.Client{Timeout: 3 * time.Second}

		healthResp, err := client.Get("http://" + boundAddr + httpx.HealthzPath)
		if err != nil {
			t.Fatalf("GET /healthz on real loopback failed: %v", err)
		}
		healthResp.Body.Close()
		if healthResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /healthz status = %d, want 200", healthResp.StatusCode)
		}

		type respResult struct {
			status int
			body   string
			err    error
		}
		slowCh := make(chan respResult, 1)
		go func() {
			resp, err := client.Get("http://" + boundAddr + "/slow")
			if err != nil {
				slowCh <- respResult{err: err}
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			slowCh <- respResult{status: resp.StatusCode, body: string(body)}
		}()

		select {
		case <-inFlightStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for in-flight request to start")
		}

		cancel()

		select {
		case err := <-runErrCh:
			t.Fatalf("Run returned prematurely while in-flight request was active: %v", err)
		case <-time.After(50 * time.Millisecond):
		}

		close(releaseInFlight)

		slowRes := <-slowCh
		if slowRes.err != nil {
			t.Fatalf("in-flight request failed during graceful shutdown: %v", slowRes.err)
		}
		if slowRes.status != http.StatusOK || !strings.Contains(slowRes.body, `"done":"yes"`) {
			t.Fatalf("in-flight response = (%d, %q), want 200 with done:yes", slowRes.status, slowRes.body)
		}

		select {
		case err := <-runErrCh:
			if err != nil {
				t.Fatalf("Run() error = %v, want nil", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for Run() to exit after in-flight request finished")
		}
	})

	t.Run("ServeReturnsDeadlineExceededWhenInFlightExceedsShutdownTimeout", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		unblock := make(chan struct{})
		defer close(unblock)

		r := chi.NewRouter()
		r.Get("/stuck", func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-unblock
		})

		opts := httpx.NewServerOptions()
		opts.Addr = "127.0.0.1:0"
		opts.ShutdownTimeout = 80 * time.Millisecond

		_, logger := newMemoryLogHandler()
		srv, err := httpx.NewServer(opts, r, httpx.WithServerLogger(logger))
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		serveErrCh := make(chan error, 1)
		go func() {
			serveErrCh <- srv.Serve(ctx, ln)
		}()

		clientDone := make(chan struct{})
		go func() {
			defer close(clientDone)
			client := &http.Client{Timeout: 2 * time.Second}
			resp, err := client.Get("http://" + ln.Addr().String() + "/stuck")
			if err == nil {
				resp.Body.Close()
			}
		}()

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for /stuck handler")
		}

		cancel()

		select {
		case err := <-serveErrCh:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Serve() error = %v, want context.DeadlineExceeded", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for Serve() shutdown timeout")
		}

		<-clientDone
	})

	t.Run("RunWithAlreadyCanceledContextReturnsImmediately", func(t *testing.T) {
		t.Parallel()

		opts := httpx.NewServerOptions()
		opts.Addr = "127.0.0.1:0"
		srv, err := httpx.NewServer(opts, chi.NewRouter())
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := srv.Run(ctx); err != nil {
			t.Fatalf("Run(canceledCtx) = %v, want nil", err)
		}
	})

	t.Run("EnforcesMaxHeaderBytesAndServerOptionsWiring", func(t *testing.T) {
		t.Parallel()

		customInternal := errs.New("custom.panic", errs.Internal, "service panic fallback")
		mem, logger := newMemoryLogHandler()
		eh := httpx.NewErrorHandler(
			httpx.WithLogger(logger),
			httpx.WithFallbackTemplate(customInternal),
		)

		r := chi.NewRouter()
		r.Get("/ok", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		r.Get("/panic", func(w http.ResponseWriter, r *http.Request) {
			panic("wired-panic")
		})

		opts := httpx.NewServerOptions()
		opts.Addr = "127.0.0.1:0"
		opts.MaxHeaderBytes = 1024
		opts.IgnoreRequestID = true

		srv, err := httpx.NewServer(opts, r,
			httpx.WithServerLogger(logger),
			httpx.WithServerErrorHandler(eh),
		)
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}

		if err := srv.Serve(context.Background(), nil); err == nil {
			t.Fatal("Serve(nil) = nil, want error")
		}

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		serveErrCh := make(chan error, 1)
		go func() {
			serveErrCh <- srv.Serve(ctx, ln)
		}()

		client := &http.Client{Timeout: 3 * time.Second}
		baseURL := "http://" + ln.Addr().String()

		req, _ := http.NewRequest(http.MethodGet, baseURL+"/panic", nil)
		req.Header.Set(httpx.HeaderRequestID, "should-be-ignored")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET /panic failed: %v", err)
		}
		errResp, _ := decodeErrorBody(t, resp)
		resp.Body.Close()

		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", resp.StatusCode)
		}
		if errResp.Code != "custom.panic" || errResp.Message != "service panic fallback" {
			t.Fatalf("errResp = %+v, want custom fallback", errResp)
		}
		if got := resp.Header.Get(httpx.HeaderRequestID); got == "should-be-ignored" || !isLowerHex32(got) {
			t.Fatalf("X-Request-ID = %q, want regenerated 32-char lowercase hex", got)
		}
		if len(mem.Entries()) < 2 {
			t.Fatalf("expected Recoverer + AccessLog entries, got %+v", mem.Entries())
		}

		bigReq, _ := http.NewRequest(http.MethodGet, baseURL+"/ok", nil)
		bigReq.Header.Set("X-Big", strings.Repeat("x", 16384))
		bigResp, err := client.Do(bigReq)
		if err != nil {
			t.Fatalf("GET /ok with oversized header failed: %v", err)
		}
		bigResp.Body.Close()
		if bigResp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
			t.Fatalf("oversized header status = %d, want 431", bigResp.StatusCode)
		}

		cancel()
		if err := <-serveErrCh; err != nil {
			t.Fatalf("Serve() error = %v, want nil", err)
		}
	})
}
