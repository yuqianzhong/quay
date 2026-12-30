package httpservice_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/yuqianzhong/quay/examples/httpservice"
	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/log"
)

type runningTestServer struct {
	baseURL string
	logFile string
	cancel  context.CancelFunc
	done    chan error
	cleanup func() error
}

func startTestHTTPServer(
	t *testing.T,
	store httpservice.NoteStore,
	extraRoutes func(r chi.Router, eh *httpx.ErrorHandler),
) *runningTestServer {
	t.Helper()

	logFile := filepath.Join(t.TempDir(), "httpservice.log")
	logOpts := log.NewOptions()
	logOpts.Service = "quay-example"
	logOpts.Level = "debug"
	logOpts.Format = "json"
	logOpts.OutputPaths = []string{logFile}

	logger, cleanup, err := log.New(logOpts)
	if err != nil {
		t.Fatalf("log.New failed: %v", err)
	}

	eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
	router := httpservice.NewRouter(store, logger, eh)
	if extraRoutes != nil {
		extraRoutes(router, eh)
	}

	srvOpts := httpx.NewServerOptions()
	srvOpts.Addr = "127.0.0.1:0"
	srvOpts.ShutdownTimeout = 3 * time.Second

	srv, err := httpx.NewServer(srvOpts, router, httpx.WithServerLogger(logger), httpx.WithServerErrorHandler(eh))
	if err != nil {
		_ = cleanup()
		t.Fatalf("NewServer failed: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = cleanup()
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, ln)
	}()

	ts := &runningTestServer{
		baseURL: "http://" + ln.Addr().String(),
		logFile: logFile,
		cancel:  cancel,
		done:    done,
		cleanup: cleanup,
	}

	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("server exited with error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("timed out waiting for server shutdown")
		}
		if err := cleanup(); err != nil {
			t.Errorf("logger cleanup failed: %v", err)
		}
	})

	return ts
}

func readLogRecords(t *testing.T, logFile string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log file %s: %v", logFile, err)
	}
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal log line %q: %v", line, err)
		}
		records = append(records, rec)
	}
	return records
}

func TestHTTPServiceCRUDAndRequestIDConsistency(t *testing.T) {
	store := httpservice.NewMemoryNoteStore()
	ts := startTestHTTPServer(t, store, nil)
	client := &http.Client{Timeout: 5 * time.Second}

	healthResp, err := client.Get(ts.baseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	healthBody, _ := io.ReadAll(healthResp.Body)
	_ = healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK || string(healthBody) != "ok" {
		t.Fatalf("GET /healthz = %d %q, want 200 \"ok\"", healthResp.StatusCode, string(healthBody))
	}

	const inboundReqID = "req-e2e-trace-001"
	createReq, err := http.NewRequest(
		http.MethodPost,
		ts.baseURL+"/api/v1/notes",
		bytes.NewBufferString(`{"title":"Quay Release","body":"Ready for v1","tag":"release"}`),
	)
	if err != nil {
		t.Fatalf("new create request: %v", err)
	}
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set(httpx.HeaderRequestID, inboundReqID)

	createResp, err := client.Do(createReq)
	if err != nil {
		t.Fatalf("POST /api/v1/notes failed: %v", err)
	}
	defer createResp.Body.Close()

	if createResp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(createResp.Body)
		t.Fatalf("POST /api/v1/notes status = %d, want 201; body=%s", createResp.StatusCode, string(body))
	}
	if got := createResp.Header.Get(httpx.HeaderRequestID); got != inboundReqID {
		t.Fatalf("response X-Request-ID = %q, want %q", got, inboundReqID)
	}

	var created httpservice.Note
	if err := json.UnmarshalRead(createResp.Body, &created); err != nil {
		t.Fatalf("decode created note: %v", err)
	}
	if created.ID <= 0 || created.Title != "Quay Release" || created.Tag != "release" {
		t.Fatalf("unexpected created note: %+v", created)
	}

	getResp, err := client.Get(fmt.Sprintf("%s/api/v1/notes/%d", ts.baseURL, created.ID))
	if err != nil {
		t.Fatalf("GET /api/v1/notes/%d failed: %v", created.ID, err)
	}
	defer getResp.Body.Close()

	if getResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(getResp.Body)
		t.Fatalf("GET /api/v1/notes/%d status = %d, want 200; body=%s", created.ID, getResp.StatusCode, string(body))
	}
	generatedReqID := getResp.Header.Get(httpx.HeaderRequestID)
	if len(generatedReqID) != 32 {
		t.Fatalf("auto-generated X-Request-ID = %q (len %d), want 32 hex chars", generatedReqID, len(generatedReqID))
	}

	var fetched httpservice.Note
	if err := json.UnmarshalRead(getResp.Body, &fetched); err != nil {
		t.Fatalf("decode fetched note: %v", err)
	}
	if fetched.ID != created.ID || fetched.Title != created.Title {
		t.Fatalf("fetched note = %+v, want ID=%d Title=%q", fetched, created.ID, created.Title)
	}

	records := readLogRecords(t, ts.logFile)
	var foundCreateBiz, foundCreateAccess bool
	var foundFetchBiz, foundFetchAccess bool
	for _, rec := range records {
		if rec["path"] == "/healthz" {
			t.Fatalf("expected /healthz to skip access log by default, found record: %v", rec)
		}
		if rec["service"] != "quay-example" {
			t.Fatalf("expected top-level service=quay-example in log record: %v", rec)
		}
		switch rec["msg"] {
		case "note created":
			if rec["request_id"] == inboundReqID {
				foundCreateBiz = true
			}
		case "note fetched":
			if rec["request_id"] == generatedReqID {
				foundFetchBiz = true
			}
		case "http access":
			if rec["request_id"] == inboundReqID && rec["route"] == "/api/v1/notes" && rec["status"] == float64(http.StatusCreated) {
				foundCreateAccess = true
			}
			if rec["request_id"] == generatedReqID && rec["route"] == "/api/v1/notes/{id}" && rec["status"] == float64(http.StatusOK) {
				foundFetchAccess = true
			}
		}
	}

	if !foundCreateBiz || !foundCreateAccess {
		t.Fatalf("expected matching request_id %q in both business log and access log; biz=%v access=%v; logs=%v",
			inboundReqID, foundCreateBiz, foundCreateAccess, records)
	}
	if !foundFetchBiz || !foundFetchAccess {
		t.Fatalf("expected matching generated request_id %q in both business log and access log; biz=%v access=%v; logs=%v",
			generatedReqID, foundFetchBiz, foundFetchAccess, records)
	}
}

func TestHTTPServiceWrappedAndJoinedBusinessErrorMapping(t *testing.T) {
	store := httpservice.NewMemoryNoteStore()
	ts := startTestHTTPServer(t, store, func(r chi.Router, eh *httpx.ErrorHandler) {
		r.Get("/test/joined-multi", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return errors.Join(
				fmt.Errorf("conflict branch: %w", httpservice.ErrDuplicateTitle),
				httpservice.ErrNoteNotFound,
			)
		}))
	})
	client := &http.Client{Timeout: 5 * time.Second}

	notFoundResp, err := client.Get(ts.baseURL + "/api/v1/notes/9999")
	if err != nil {
		t.Fatalf("GET missing note: %v", err)
	}
	defer notFoundResp.Body.Close()

	if notFoundResp.StatusCode != http.StatusNotFound {
		t.Fatalf("wrapped ErrNoteNotFound status = %d, want 404", notFoundResp.StatusCode)
	}
	var nfErr httpx.ErrorResponse
	if err := json.UnmarshalRead(notFoundResp.Body, &nfErr); err != nil {
		t.Fatalf("decode 404 body: %v", err)
	}
	if nfErr.Code != httpservice.ErrNoteNotFound.Code() {
		t.Fatalf("404 code = %q, want %q", nfErr.Code, httpservice.ErrNoteNotFound.Code())
	}

	invalidResp, err := client.Post(ts.baseURL+"/api/v1/notes", "application/json", bytes.NewBufferString(`{"title":"","body":""}`))
	if err != nil {
		t.Fatalf("POST invalid note: %v", err)
	}
	defer invalidResp.Body.Close()

	if invalidResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("errors.Join validation status = %d, want 400", invalidResp.StatusCode)
	}
	var invErr httpx.ErrorResponse
	if err := json.UnmarshalRead(invalidResp.Body, &invErr); err != nil {
		t.Fatalf("decode 400 body: %v", err)
	}
	if invErr.Code != httpservice.ErrInvalidNote.Code() {
		t.Fatalf("400 code = %q, want %q", invErr.Code, httpservice.ErrInvalidNote.Code())
	}

	joinedResp, err := client.Get(ts.baseURL + "/test/joined-multi")
	if err != nil {
		t.Fatalf("GET /test/joined-multi: %v", err)
	}
	defer joinedResp.Body.Close()

	if joinedResp.StatusCode != http.StatusConflict {
		t.Fatalf("joined multi-error status = %d, want 409 (depth-first first match)", joinedResp.StatusCode)
	}
	var joinErr httpx.ErrorResponse
	if err := json.UnmarshalRead(joinedResp.Body, &joinErr); err != nil {
		t.Fatalf("decode 409 body: %v", err)
	}
	if joinErr.Code != httpservice.ErrDuplicateTitle.Code() {
		t.Fatalf("409 code = %q, want %q", joinErr.Code, httpservice.ErrDuplicateTitle.Code())
	}
}

func TestHTTPServiceUnknownErrorAndPanicReturnSafePublicMessage(t *testing.T) {
	store := httpservice.NewMemoryNoteStore()
	const unknownSecret = "internal_sql_secret_98765"
	const panicSecret = "panic_secret_token_54321"

	ts := startTestHTTPServer(t, store, func(r chi.Router, eh *httpx.ErrorHandler) {
		r.Get("/test/unknown-err", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
			return fmt.Errorf("driver failure: %s", unknownSecret)
		}))
		r.Get("/test/panic", func(w http.ResponseWriter, r *http.Request) {
			panic("unexpected crash: " + panicSecret)
		})
	})
	client := &http.Client{Timeout: 5 * time.Second}

	unkReq, _ := http.NewRequest(http.MethodGet, ts.baseURL+"/test/unknown-err", nil)
	unkReq.Header.Set(httpx.HeaderRequestID, "req-unknown-err-1")
	unkResp, err := client.Do(unkReq)
	if err != nil {
		t.Fatalf("GET /test/unknown-err: %v", err)
	}
	unkBody, _ := io.ReadAll(unkResp.Body)
	_ = unkResp.Body.Close()

	if unkResp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("unknown error status = %d, want 500", unkResp.StatusCode)
	}
	if strings.Contains(string(unkBody), unknownSecret) {
		t.Fatalf("unknown internal error leaked to client body: %s", string(unkBody))
	}
	var unkErrResp httpx.ErrorResponse
	if err := json.Unmarshal(unkBody, &unkErrResp); err != nil {
		t.Fatalf("unmarshal unknown error body %q: %v", string(unkBody), err)
	}
	if unkErrResp.Code != httpx.ErrInternal.Code() || unkErrResp.Message != httpx.ErrInternal.Message() {
		t.Fatalf("unknown error response = %+v, want safe ErrInternal", unkErrResp)
	}

	panicReq, _ := http.NewRequest(http.MethodGet, ts.baseURL+"/test/panic", nil)
	panicReq.Header.Set(httpx.HeaderRequestID, "req-panic-1")
	panicResp, err := client.Do(panicReq)
	if err != nil {
		t.Fatalf("GET /test/panic: %v", err)
	}
	panicBody, _ := io.ReadAll(panicResp.Body)
	_ = panicResp.Body.Close()

	if panicResp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", panicResp.StatusCode)
	}
	if strings.Contains(string(panicBody), panicSecret) {
		t.Fatalf("panic details leaked to client body: %s", string(panicBody))
	}
	var panicErrResp httpx.ErrorResponse
	if err := json.Unmarshal(panicBody, &panicErrResp); err != nil {
		t.Fatalf("unmarshal panic error body %q: %v", string(panicBody), err)
	}
	if panicErrResp.Code != httpx.ErrInternal.Code() || panicErrResp.Message != httpx.ErrInternal.Message() {
		t.Fatalf("panic error response = %+v, want safe ErrInternal", panicErrResp)
	}

	healthResp, err := client.Get(ts.baseURL + "/healthz")
	if err != nil {
		t.Fatalf("server should remain healthy after panic: %v", err)
	}
	_ = healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("healthz after panic = %d, want 200", healthResp.StatusCode)
	}

	records := readLogRecords(t, ts.logFile)
	var loggedUnknown, loggedPanic bool
	for _, rec := range records {
		rawLine, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal log record: %v", err)
		}
		lineStr := string(rawLine)
		if rec["request_id"] == "req-unknown-err-1" && rec["level"] == "ERROR" && strings.Contains(lineStr, unknownSecret) {
			loggedUnknown = true
		}
		if rec["request_id"] == "req-panic-1" && rec["level"] == "ERROR" && strings.Contains(lineStr, panicSecret) {
			loggedPanic = true
		}
	}
	if !loggedUnknown {
		t.Fatalf("expected server ERROR log containing unknown error cause with matching request_id; logs=%v", records)
	}
	if !loggedPanic {
		t.Fatalf("expected server ERROR log containing panic details with matching request_id; logs=%v", records)
	}
}

func TestHTTPServiceGracefulShutdownCompletesInFlightRequests(t *testing.T) {
	store := httpservice.NewMemoryNoteStore()
	started := make(chan struct{})
	release := make(chan struct{})

	logger := slog.New(slog.DiscardHandler)
	eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
	router := httpservice.NewRouter(store, logger, eh)
	router.Get("/test/slow", eh.Handle(func(w http.ResponseWriter, r *http.Request) error {
		close(started)
		<-release
		return httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "completed"})
	}))

	srvOpts := httpx.NewServerOptions()
	srvOpts.Addr = "127.0.0.1:0"
	srvOpts.ShutdownTimeout = 3 * time.Second

	srv, err := httpx.NewServer(srvOpts, router, httpx.WithServerLogger(logger), httpx.WithServerErrorHandler(eh))
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(runCtx, ln)
	}()

	type respResult struct {
		status int
		body   string
		err    error
	}
	respCh := make(chan respResult, 1)
	go func() {
		resp, reqErr := http.Get("http://" + ln.Addr().String() + "/test/slow")
		if reqErr != nil {
			respCh <- respResult{err: reqErr}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		respCh <- respResult{status: resp.StatusCode, body: string(b)}
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-flight request to reach handler")
	}

	cancel()

	select {
	case err := <-serveErrCh:
		t.Fatalf("server exited before in-flight request finished: %v", err)
	case <-time.After(60 * time.Millisecond):
	}

	close(release)

	select {
	case res := <-respCh:
		if res.err != nil {
			t.Fatalf("in-flight request failed during graceful shutdown: %v", res.err)
		}
		if res.status != http.StatusOK || !strings.Contains(res.body, `"completed"`) {
			t.Fatalf("in-flight response = %d %q, want 200 completed", res.status, res.body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-flight response")
	}

	select {
	case err := <-serveErrCh:
		if err != nil {
			t.Fatalf("server graceful shutdown returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server graceful shutdown to finish")
	}
}
