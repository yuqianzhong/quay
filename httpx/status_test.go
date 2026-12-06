package httpx_test

import (
	"net/http"
	"testing"

	"github.com/yuqianzhong/quay/errs"
	"github.com/yuqianzhong/quay/httpx"
)

func TestDefaultStatusCodeMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		kind errs.Kind
		want int
	}{
		{name: "InvalidArgument", kind: errs.InvalidArgument, want: http.StatusBadRequest},
		{name: "Unauthenticated", kind: errs.Unauthenticated, want: http.StatusUnauthorized},
		{name: "PermissionDenied", kind: errs.PermissionDenied, want: http.StatusForbidden},
		{name: "NotFound", kind: errs.NotFound, want: http.StatusNotFound},
		{name: "Conflict", kind: errs.Conflict, want: http.StatusConflict},
		{name: "PreconditionFailed", kind: errs.PreconditionFailed, want: http.StatusPreconditionFailed},
		{name: "TooManyRequests", kind: errs.TooManyRequests, want: http.StatusTooManyRequests},
		{name: "Internal", kind: errs.Internal, want: http.StatusInternalServerError},
		{name: "Unavailable", kind: errs.Unavailable, want: http.StatusServiceUnavailable},
		{name: "DeadlineExceeded", kind: errs.DeadlineExceeded, want: http.StatusGatewayTimeout},
		{name: "ZeroKind", kind: errs.Kind(0), want: http.StatusInternalServerError},
		{name: "UndefinedKind", kind: errs.Kind(255), want: http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := httpx.DefaultStatusCode(tc.kind); got != tc.want {
				t.Fatalf("DefaultStatusCode(%v) = %d, want %d", tc.kind, got, tc.want)
			}
		})
	}
}

func TestErrorHandlerStatusCodeOverrides(t *testing.T) {
	t.Parallel()

	eh := httpx.NewErrorHandler(
		httpx.WithStatusCode(errs.InvalidArgument, http.StatusUnprocessableEntity),
		httpx.WithStatusCode(errs.Conflict, http.StatusBadRequest),
		httpx.WithStatusCode(errs.Kind(0), http.StatusTeapot),
		httpx.WithStatusCode(errs.NotFound, 99),
		httpx.WithStatusCode(errs.Unavailable, 600),
	)

	if got := eh.StatusCode(errs.InvalidArgument); got != http.StatusUnprocessableEntity {
		t.Fatalf("StatusCode(InvalidArgument) = %d, want %d", got, http.StatusUnprocessableEntity)
	}
	if got := eh.StatusCode(errs.Conflict); got != http.StatusBadRequest {
		t.Fatalf("StatusCode(Conflict) = %d, want %d", got, http.StatusBadRequest)
	}
	if got := eh.StatusCode(errs.NotFound); got != http.StatusNotFound {
		t.Fatalf("StatusCode(NotFound) = %d, want %d", got, http.StatusNotFound)
	}
	if got := eh.StatusCode(errs.Unavailable); got != http.StatusServiceUnavailable {
		t.Fatalf("StatusCode(Unavailable) = %d, want %d", got, http.StatusServiceUnavailable)
	}
	if got := eh.StatusCode(errs.Kind(0)); got != http.StatusInternalServerError {
		t.Fatalf("StatusCode(0) = %d, want %d", got, http.StatusInternalServerError)
	}

	var nilHandler *httpx.ErrorHandler
	if got := nilHandler.StatusCode(errs.NotFound); got != http.StatusNotFound {
		t.Fatalf("nilHandler.StatusCode(NotFound) = %d, want %d", got, http.StatusNotFound)
	}
}
