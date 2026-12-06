package httpx_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yuqianzhong/quay/httpx"
)

type minimalResponseWriter struct {
	header http.Header
	status int
	body   []byte
}

func (m *minimalResponseWriter) Header() http.Header {
	if m.header == nil {
		m.header = make(http.Header)
	}
	return m.header
}

func (m *minimalResponseWriter) WriteHeader(code int) {
	m.status = code
}

func (m *minimalResponseWriter) Write(p []byte) (int, error) {
	m.body = append(m.body, p...)
	return len(p), nil
}

func TestResponseWriterTrackingAndCompatibility(t *testing.T) {
	t.Parallel()

	t.Run("TracksStatusBytesAndUnwrap", func(t *testing.T) {
		t.Parallel()

		type observation struct {
			beforeWritten bool
			afterWritten  bool
			gotStatus     int
			gotBytes      int
			unwrappedSame bool
			doubleSame    bool
			flushErr      error
			deadlineErr   error
		}
		obsCh := make(chan observation, 1)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rw := httpx.WrapResponseWriter(w)
			obs := observation{
				unwrappedSame: rw.Unwrap() == w,
				doubleSame:    httpx.WrapResponseWriter(rw) == rw,
				beforeWritten: rw.HeaderWritten(),
			}

			rc := http.NewResponseController(rw)
			obs.deadlineErr = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))

			rw.WriteHeader(http.StatusCreated)
			rw.WriteHeader(http.StatusInternalServerError)
			_, _ = rw.Write([]byte("hello"))
			obs.flushErr = rc.Flush()

			obs.afterWritten = rw.HeaderWritten()
			obs.gotStatus = rw.StatusCode()
			obs.gotBytes = rw.BytesWritten()
			obsCh <- obs
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		obs := <-obsCh

		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("HTTP status = %d, want %d", resp.StatusCode, http.StatusCreated)
		}
		if string(body) != "hello" {
			t.Fatalf("body = %q, want %q", string(body), "hello")
		}
		if !obs.unwrappedSame {
			t.Fatal("Unwrap() did not return underlying ResponseWriter")
		}
		if !obs.doubleSame {
			t.Fatal("WrapResponseWriter(rw) did not reuse existing *ResponseWriter")
		}
		if obs.beforeWritten {
			t.Fatal("HeaderWritten() before write = true, want false")
		}
		if !obs.afterWritten {
			t.Fatal("HeaderWritten() after write = false, want true")
		}
		if obs.gotStatus != http.StatusCreated {
			t.Fatalf("StatusCode() = %d, want %d", obs.gotStatus, http.StatusCreated)
		}
		if obs.gotBytes != len("hello") {
			t.Fatalf("BytesWritten() = %d, want %d", obs.gotBytes, len("hello"))
		}
		if obs.flushErr != nil {
			t.Fatalf("ResponseController.Flush() error = %v, want nil", obs.flushErr)
		}
		if obs.deadlineErr != nil {
			t.Fatalf("ResponseController.SetWriteDeadline() error = %v, want nil", obs.deadlineErr)
		}
	})

	t.Run("Implicit200OnWriteAndFlusherInterface", func(t *testing.T) {
		t.Parallel()

		type observation struct {
			gotStatus  int
			gotWritten bool
			isFlusher  bool
			gotBytes   int
		}
		obsCh := make(chan observation, 1)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rw := httpx.WrapResponseWriter(w)
			var obs observation
			var flusher http.Flusher
			flusher, obs.isFlusher = any(rw).(http.Flusher)
			if obs.isFlusher {
				flusher.Flush()
			}
			obs.gotWritten = rw.HeaderWritten()
			obs.gotStatus = rw.StatusCode()
			_, _ = rw.Write([]byte("ok"))
			obs.gotBytes = rw.BytesWritten()
			obsCh <- obs
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		obs := <-obsCh

		if !obs.isFlusher {
			t.Fatal("*ResponseWriter does not implement http.Flusher")
		}
		if !obs.gotWritten {
			t.Fatal("HeaderWritten() after Flush() = false, want true")
		}
		if obs.gotStatus != http.StatusOK {
			t.Fatalf("StatusCode() after Flush() = %d, want %d", obs.gotStatus, http.StatusOK)
		}
		if obs.gotBytes != 2 {
			t.Fatalf("BytesWritten() = %d, want 2", obs.gotBytes)
		}
	})

	t.Run("Informational1xxDoesNotFinalizeHeaderAndNonFlusherReturnsErrNotSupported", func(t *testing.T) {
		t.Parallel()

		raw := &minimalResponseWriter{}
		rw := httpx.WrapResponseWriter(raw)

		if err := http.NewResponseController(rw).Flush(); !errors.Is(err, http.ErrNotSupported) {
			t.Fatalf("Flush() on non-flusher = %v, want http.ErrNotSupported", err)
		}
		if rw.HeaderWritten() {
			t.Fatal("HeaderWritten() after unsupported Flush() = true, want false")
		}

		rw.WriteHeader(http.StatusEarlyHints)
		if rw.HeaderWritten() {
			t.Fatal("HeaderWritten() after 103 Early Hints = true, want false")
		}
		rw.WriteHeader(http.StatusAccepted)
		if !rw.HeaderWritten() || rw.StatusCode() != http.StatusAccepted {
			t.Fatalf("after 202: written=%v status=%d, want true/202", rw.HeaderWritten(), rw.StatusCode())
		}
	})

	t.Run("WrapNilReturnsNil", func(t *testing.T) {
		t.Parallel()
		if httpx.WrapResponseWriter(nil) != nil {
			t.Fatal("WrapResponseWriter(nil) != nil")
		}
	})
}
