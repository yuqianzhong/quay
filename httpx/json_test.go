package httpx_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yuqianzhong/quay/errs"
	"github.com/yuqianzhong/quay/httpx"
)

func TestWriteJSON(t *testing.T) {
	t.Parallel()

	t.Run("WritesDirectResourceJSONWithoutEnvelope", func(t *testing.T) {
		t.Parallel()

		type item struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}

		errCh := make(chan error, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			errCh <- httpx.WriteJSON(w, http.StatusCreated, item{ID: "ord-1", Name: "book"})
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		defer resp.Body.Close()

		if writeErr := <-errCh; writeErr != nil {
			t.Fatalf("WriteJSON unexpected error: %v", writeErr)
		}
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusCreated)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("Content-Type = %q, want application/json", ct)
		}

		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body failed: %v", err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal response failed: %v (raw=%q)", err, string(raw))
		}
		if len(got) != 2 || got["id"] != "ord-1" || got["name"] != "book" {
			t.Fatalf("body = %#v, want direct resource {id:ord-1, name:book}", got)
		}
	})

	t.Run("MarshalFailureDoesNotWriteHeadersOrBody", func(t *testing.T) {
		t.Parallel()

		type observation struct {
			headerWrittenAfterFail bool
			contentTypeAfterFail   string
			writeErr               error
		}
		obsCh := make(chan observation, 1)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rw := httpx.WrapResponseWriter(w)
			writeErr := httpx.WriteJSON(rw, http.StatusOK, map[string]any{"bad": math.NaN()})
			obsCh <- observation{
				headerWrittenAfterFail: rw.HeaderWritten(),
				contentTypeAfterFail:   rw.Header().Get("Content-Type"),
				writeErr:               writeErr,
			}
			rw.Header().Set("Content-Type", "text/plain")
			rw.WriteHeader(http.StatusInternalServerError)
			_, _ = rw.Write([]byte("fallback"))
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		obs := <-obsCh

		if obs.writeErr == nil {
			t.Fatal("WriteJSON with NaN error = nil, want non-nil")
		}
		if obs.headerWrittenAfterFail {
			t.Fatal("HeaderWritten() after marshal failure = true, want false")
		}
		if obs.contentTypeAfterFail != "" {
			t.Fatalf("Content-Type after marshal failure = %q, want empty", obs.contentTypeAfterFail)
		}
		if resp.StatusCode != http.StatusInternalServerError || string(body) != "fallback" {
			t.Fatalf("got status=%d body=%q, want 500/fallback", resp.StatusCode, string(body))
		}
	})

	t.Run("NoContentWritesStatusWithoutBody", func(t *testing.T) {
		t.Parallel()

		errCh := make(chan error, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			errCh <- httpx.WriteJSON(w, http.StatusNoContent, nil)
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)

		if writeErr := <-errCh; writeErr != nil {
			t.Fatalf("WriteJSON(204) unexpected error: %v", writeErr)
		}
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", resp.StatusCode)
		}
		if len(body) != 0 {
			t.Fatalf("body = %q, want empty", string(body))
		}
	})

	t.Run("EncodesNilSliceAsEmptyArrayUnderJSONV2", func(t *testing.T) {
		t.Parallel()

		type listResp struct {
			Items []string `json:"items"`
		}

		errCh := make(chan error, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			errCh <- httpx.WriteJSON(w, http.StatusOK, listResp{})
		}))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		defer resp.Body.Close()

		if writeErr := <-errCh; writeErr != nil {
			t.Fatalf("WriteJSON unexpected error: %v", writeErr)
		}
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body failed: %v", err)
		}
		if got := strings.TrimSpace(string(raw)); got != `{"items":[]}` {
			t.Fatalf("body = %q, want %q", got, `{"items":[]}`)
		}
	})
}

type errReader struct {
	err error
}

func (e errReader) Read(_ []byte) (int, error) {
	return 0, e.err
}

func (e errReader) Close() error {
	return nil
}

func TestDecodeJSON(t *testing.T) {
	t.Parallel()

	type createOrderReq struct {
		Name string `json:"name"`
		Qty  int    `json:"qty"`
	}

	if httpx.DefaultMaxBodyBytes != 1<<20 {
		t.Fatalf("DefaultMaxBodyBytes = %d, want %d", httpx.DefaultMaxBodyBytes, 1<<20)
	}

	t.Run("DecodesValidJSONOverHTTP", func(t *testing.T) {
		t.Parallel()

		type result struct {
			got createOrderReq
			err error
		}
		resCh := make(chan result, 1)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var dst createOrderReq
			err := httpx.DecodeJSON(r, &dst)
			resCh <- result{got: dst, err: err}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		resp, err := srv.Client().Post(srv.URL, "application/json", strings.NewReader(`  {"name":"pen","qty":3,"extra":"ignored"}  `))
		if err != nil {
			t.Fatalf("POST failed: %v", err)
		}
		resp.Body.Close()

		res := <-resCh
		if res.err != nil {
			t.Fatalf("DecodeJSON error = %v, want nil", res.err)
		}
		if res.got.Name != "pen" || res.got.Qty != 3 {
			t.Fatalf("decoded = %+v, want {Name:pen Qty:3}", res.got)
		}
	})

	t.Run("EnforcesDefault1MiBLimit", func(t *testing.T) {
		t.Parallel()

		type blob struct {
			Data string `json:"data"`
		}

		prefix := `{"data":"`
		suffix := `"}`
		exactPayload := prefix + strings.Repeat("a", int(httpx.DefaultMaxBodyBytes)-len(prefix)-len(suffix)) + suffix
		if int64(len(exactPayload)) != httpx.DefaultMaxBodyBytes {
			t.Fatalf("exactPayload len = %d, want %d", len(exactPayload), httpx.DefaultMaxBodyBytes)
		}
		overPayload := prefix + strings.Repeat("a", int(httpx.DefaultMaxBodyBytes)-len(prefix)-len(suffix)+1) + suffix

		errCh := make(chan error, 2)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var dst blob
			errCh <- httpx.DecodeJSON(r, &dst)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		resp, err := srv.Client().Post(srv.URL, "application/json", strings.NewReader(exactPayload))
		if err != nil {
			t.Fatalf("POST exact 1MiB failed: %v", err)
		}
		resp.Body.Close()
		if gotErr := <-errCh; gotErr != nil {
			t.Fatalf("exact 1MiB DecodeJSON error = %v, want nil", gotErr)
		}

		resp, err = srv.Client().Post(srv.URL, "application/json", strings.NewReader(overPayload))
		if err != nil {
			t.Fatalf("POST over 1MiB failed: %v", err)
		}
		resp.Body.Close()

		overErr := <-errCh
		bizErr, ok := errs.From(overErr)
		if !ok {
			t.Fatalf("over 1MiB error = %T (%v), want *errs.Error", overErr, overErr)
		}
		if bizErr.Kind() != errs.InvalidArgument {
			t.Fatalf("Kind = %v, want InvalidArgument", bizErr.Kind())
		}
		if _, ok := errors.AsType[*http.MaxBytesError](overErr); !ok {
			t.Fatalf("expected wrapped *http.MaxBytesError, got cause %v", bizErr.Cause())
		}
	})

	t.Run("ConfigurableMaxBodyBytes", func(t *testing.T) {
		t.Parallel()

		errCh := make(chan error, 2)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var dst createOrderReq
			switch r.URL.Path {
			case "/small":
				errCh <- httpx.DecodeJSON(r, &dst, httpx.WithMaxBodyBytes(16))
			case "/zero-limit":
				errCh <- httpx.DecodeJSON(r, &dst, httpx.WithMaxBodyBytes(0))
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		resp, err := srv.Client().Post(srv.URL+"/small", "application/json", strings.NewReader(`{"name":"longer-than-16-bytes"}`))
		if err != nil {
			t.Fatalf("POST /small failed: %v", err)
		}
		resp.Body.Close()
		smallErr := <-errCh
		if bizErr, ok := errs.From(smallErr); !ok || bizErr.Kind() != errs.InvalidArgument {
			t.Fatalf("/small err = %v, want InvalidArgument", smallErr)
		}

		resp, err = srv.Client().Post(srv.URL+"/zero-limit", "application/json", strings.NewReader(`{"name":"ok","qty":1}`))
		if err != nil {
			t.Fatalf("POST /zero-limit failed: %v", err)
		}
		resp.Body.Close()
		if nonPositiveErr := <-errCh; nonPositiveErr != nil {
			t.Fatalf("/zero-limit err = %v, want nil", nonPositiveErr)
		}
	})

	t.Run("InvalidInputsMapToInvalidArgument", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			body string
		}{
			{name: "EmptyBody", body: ""},
			{name: "WhitespaceOnly", body: "   \n\t  "},
			{name: "SyntaxError", body: `{"name":`},
			{name: "NotJSON", body: `hello`},
			{name: "TypeMismatch", body: `{"name":"book","qty":"three"}`},
			{name: "DuplicateKeys", body: `{"name":"a","name":"b","qty":1}`},
			{name: "MultipleJSONValues", body: `{"name":"a","qty":1}{"name":"b","qty":2}`},
			{name: "TrailingGarbage", body: `{"name":"a","qty":1} trailing`},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				errCh := make(chan error, 1)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var dst createOrderReq
					errCh <- httpx.DecodeJSON(r, &dst)
					w.WriteHeader(http.StatusOK)
				}))
				defer srv.Close()

				resp, err := srv.Client().Post(srv.URL, "application/json", bytes.NewBufferString(tc.body))
				if err != nil {
					t.Fatalf("POST failed: %v", err)
				}
				resp.Body.Close()

				gotErr := <-errCh
				bizErr, ok := errs.From(gotErr)
				if !ok {
					t.Fatalf("error = %T (%v), want *errs.Error", gotErr, gotErr)
				}
				if bizErr.Kind() != errs.InvalidArgument {
					t.Fatalf("Kind = %v, want InvalidArgument", bizErr.Kind())
				}
				if bizErr.Message() == "" {
					t.Fatal("Message is empty")
				}
				if strings.Contains(bizErr.Message(), "createOrderReq") {
					t.Fatalf("Message leaked internal Go struct name: %q", bizErr.Message())
				}
			})
		}
	})

	t.Run("TypeMismatchReportsJSONFieldPathWithoutStructName", func(t *testing.T) {
		t.Parallel()

		type nestedPayload struct {
			Inner struct {
				Count int `json:"count"`
			} `json:"inner"`
		}

		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"inner":{"count":"bad"}}`))
		var dst nestedPayload
		err := httpx.DecodeJSON(req, &dst)
		bizErr, ok := errs.From(err)
		if !ok || bizErr.Kind() != errs.InvalidArgument {
			t.Fatalf("error = %T (%v), want InvalidArgument", err, err)
		}
		if want := "invalid value for field inner.count"; bizErr.Message() != want {
			t.Fatalf("Message = %q, want %q", bizErr.Message(), want)
		}
		if strings.Contains(bizErr.Message(), "nestedPayload") {
			t.Fatalf("Message leaked internal Go struct name: %q", bizErr.Message())
		}
	})

	t.Run("ServerBugsAndContextErrorsAreNotConvertedToInvalidArgument", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"a"}`))
		var nonPtr createOrderReq
		err := httpx.DecodeJSON(req, nonPtr)
		if _, ok := errors.AsType[*json.SemanticError](err); !ok {
			t.Fatalf("non-pointer dst error = %T (%v), want *json.SemanticError", err, err)
		}
		if _, ok := errs.From(err); ok {
			t.Fatalf("non-pointer dst should not be converted to business error, got %v", err)
		}

		nilPtrReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"a"}`))
		var nilPtr *createOrderReq
		err = httpx.DecodeJSON(nilPtrReq, nilPtr)
		if _, ok := errors.AsType[*json.SemanticError](err); !ok {
			t.Fatalf("typed nil dst error = %T (%v), want *json.SemanticError", err, err)
		}
		if _, ok := errs.From(err); ok {
			t.Fatalf("typed nil dst should not be converted to business error, got %v", err)
		}

		nilAnyReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"a"}`))
		err = httpx.DecodeJSON(nilAnyReq, nil)
		if _, ok := errors.AsType[*json.SemanticError](err); !ok {
			t.Fatalf("nil dst error = %T (%v), want *json.SemanticError", err, err)
		}
		if _, ok := errs.From(err); ok {
			t.Fatalf("nil dst should not be converted to business error, got %v", err)
		}

		canceledReq := httptest.NewRequest(http.MethodPost, "/", errReader{err: context.Canceled})
		err = httpx.DecodeJSON(canceledReq, &nonPtr)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled reader error = %v, want context.Canceled", err)
		}
		if _, ok := errs.From(err); ok {
			t.Fatalf("context.Canceled should not be converted to business error, got %v", err)
		}

		deadlineReq := httptest.NewRequest(http.MethodPost, "/", errReader{err: context.DeadlineExceeded})
		err = httpx.DecodeJSON(deadlineReq, &nonPtr)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline reader error = %v, want context.DeadlineExceeded", err)
		}
		if _, ok := errs.From(err); ok {
			t.Fatalf("context.DeadlineExceeded should not be converted to business error, got %v", err)
		}

		if err := httpx.DecodeJSON(nil, &nonPtr); err == nil {
			t.Fatal("DecodeJSON(nil, &dst) = nil, want InvalidArgument")
		} else if bizErr, ok := errs.From(err); !ok || bizErr.Kind() != errs.InvalidArgument {
			t.Fatalf("DecodeJSON(nil, &dst) = %v, want InvalidArgument", err)
		}
	})
}
