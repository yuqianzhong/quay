package errs_test

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/yuqianzhong/quay/errs"
)

func TestKindsBuiltInSet(t *testing.T) {
	want := []struct {
		kind errs.Kind
		name string
	}{
		{errs.InvalidArgument, "invalid_argument"},
		{errs.Unauthenticated, "unauthenticated"},
		{errs.PermissionDenied, "permission_denied"},
		{errs.NotFound, "not_found"},
		{errs.Conflict, "conflict"},
		{errs.PreconditionFailed, "precondition_failed"},
		{errs.TooManyRequests, "too_many_requests"},
		{errs.Internal, "internal"},
		{errs.Unavailable, "unavailable"},
		{errs.DeadlineExceeded, "deadline_exceeded"},
	}

	seen := make(map[errs.Kind]bool, len(want))
	for _, tc := range want {
		if !tc.kind.Valid() {
			t.Errorf("Kind %q (%d) should be valid", tc.name, tc.kind)
		}
		if got := tc.kind.String(); got != tc.name {
			t.Errorf("Kind(%d).String() = %q, want %q", tc.kind, got, tc.name)
		}
		if seen[tc.kind] {
			t.Errorf("duplicate Kind value %d for %q", tc.kind, tc.name)
		}
		seen[tc.kind] = true
	}

	if len(seen) != 10 {
		t.Fatalf("expected 10 distinct built-in kinds, got %d", len(seen))
	}

	for _, invalid := range []errs.Kind{0, errs.Kind(11), errs.Kind(255)} {
		if invalid.Valid() {
			t.Errorf("Kind(%d) should be invalid", invalid)
		}
		if got := invalid.String(); got != "unknown" {
			t.Errorf("invalid Kind(%d).String() = %q, want %q", invalid, got, "unknown")
		}
	}
}

func TestTemplatePropertiesAndErrorInterface(t *testing.T) {
	tpl := errs.New(100404, errs.NotFound, "user not found")

	if got := tpl.Code(); got != 100404 {
		t.Errorf("Code() = %d, want 100404", got)
	}
	if got := tpl.Kind(); got != errs.NotFound {
		t.Errorf("Kind() = %v, want %v", got, errs.NotFound)
	}
	if got := tpl.Message(); got != "user not found" {
		t.Errorf("Message() = %q, want %q", got, "user not found")
	}

	var err error = tpl
	if got := err.Error(); got != "[100404 not_found] user not found" {
		t.Errorf("Error() = %q, want %q", got, "[100404 not_found] user not found")
	}
}

func TestTemplateConcurrentReuse(t *testing.T) {
	tpl := errs.New(100409, errs.Conflict, "resource already exists")

	const workers = 32
	const iterations = 100
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for range iterations {
				if tpl.Code() != 100409 || tpl.Kind() != errs.Conflict || tpl.Message() != "resource already exists" {
					t.Errorf("unexpected template values: code=%d kind=%v msg=%q", tpl.Code(), tpl.Kind(), tpl.Message())
				}
				if tpl.Error() == "" {
					t.Errorf("Error() should not be empty")
				}
			}
		}()
	}
	wg.Wait()
}

func TestTemplateFailFastPanics(t *testing.T) {
	cases := []struct {
		name string
		code int
		kind errs.Kind
	}{
		{name: "zero code", code: 0, kind: errs.InvalidArgument},
		{name: "negative code", code: -1, kind: errs.InvalidArgument},
		{name: "zero kind", code: 1001, kind: 0},
		{name: "undefined kind", code: 1001, kind: errs.Kind(99)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r == nil {
					t.Fatalf("errs.New(%d, %v, ...) expected panic, got none", tc.code, tc.kind)
				}
			}()
			_ = errs.New(tc.code, tc.kind, "msg")
		})
	}
}

func TestTemplateDerivationWithoutPollution(t *testing.T) {
	tpl := errs.New(100400, errs.InvalidArgument, "invalid request")
	rootCause := errors.New("db syntax error")

	e1 := tpl.New()
	if e1 == nil {
		t.Fatal("tpl.New() returned nil")
	}
	if e1.Code() != 100400 || e1.Kind() != errs.InvalidArgument || e1.Message() != "invalid request" || e1.Cause() != nil {
		t.Errorf("unexpected e1: code=%d kind=%v msg=%q cause=%v", e1.Code(), e1.Kind(), e1.Message(), e1.Cause())
	}

	e2 := tpl.WithMessage("email is required")
	if e2.Code() != 100400 || e2.Kind() != errs.InvalidArgument || e2.Message() != "email is required" || e2.Cause() != nil {
		t.Errorf("unexpected e2: code=%d kind=%v msg=%q cause=%v", e2.Code(), e2.Kind(), e2.Message(), e2.Cause())
	}

	e3 := tpl.WithMessagef("field %q is invalid", "age")
	if e3.Message() != `field "age" is invalid` {
		t.Errorf("e3.Message() = %q, want %q", e3.Message(), `field "age" is invalid`)
	}

	e4 := tpl.Wrap(rootCause)
	if e4.Cause() != rootCause || e4.Message() != "invalid request" {
		t.Errorf("unexpected e4: msg=%q cause=%v", e4.Message(), e4.Cause())
	}

	e5 := tpl.Wrapf(rootCause, "parameter %s invalid", "id")
	if e5.Cause() != rootCause || e5.Message() != "parameter id invalid" {
		t.Errorf("unexpected e5: msg=%q cause=%v", e5.Message(), e5.Cause())
	}

	e6 := tpl.WithStack()
	if e6 == nil || e6.Code() != 100400 || e6.Stack() == "" {
		t.Errorf("tpl.WithStack() should return valid error with stack, got err=%v stack=%q", e6, e6.Stack())
	}

	e7 := tpl.WrapWithStack(rootCause)
	if e7 == nil || e7.Cause() != rootCause || e7.Stack() == "" {
		t.Errorf("tpl.WrapWithStack() should return valid error with cause and stack, got err=%v cause=%v stack=%q", e7, e7.Cause(), e7.Stack())
	}

	e8 := e4.WithMessage("overridden on error")
	if e8.Message() != "overridden on error" || e8.Cause() != rootCause {
		t.Errorf("unexpected e8: msg=%q cause=%v", e8.Message(), e8.Cause())
	}
	if e4.Message() != "invalid request" {
		t.Errorf("e4 was mutated: msg=%q", e4.Message())
	}

	if tpl.Code() != 100400 || tpl.Kind() != errs.InvalidArgument || tpl.Message() != "invalid request" {
		t.Errorf("template was polluted: code=%d kind=%v msg=%q", tpl.Code(), tpl.Kind(), tpl.Message())
	}
}

func TestTemplateConcurrentDerivationsIsolated(t *testing.T) {
	tpl := errs.New(100404, errs.NotFound, "not found")

	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(id int) {
			defer wg.Done()
			msg := fmt.Sprintf("item %d not found", id)
			cause := fmt.Errorf("cause-%d", id)
			derived := tpl.Wrapf(cause, "%s", msg)
			if derived.Code() != 100404 || derived.Message() != msg || derived.Cause() != cause {
				t.Errorf("worker %d got unexpected derived error: msg=%q cause=%v", id, derived.Message(), derived.Cause())
			}
		}(i)
	}
	wg.Wait()

	if tpl.Message() != "not found" {
		t.Fatalf("template message changed after concurrent derivations: %q", tpl.Message())
	}
}

func TestWrapNilReturnsValidBusinessError(t *testing.T) {
	tpl := errs.New(100500, errs.Internal, "internal failure")

	cases := []struct {
		name    string
		err     *errs.Error
		wantMsg string
	}{
		{name: "Template.Wrap(nil)", err: tpl.Wrap(nil), wantMsg: "internal failure"},
		{name: "Template.Wrapf(nil)", err: tpl.Wrapf(nil, "custom %d", 42), wantMsg: "custom 42"},
		{name: "Template.WrapWithStack(nil)", err: tpl.WrapWithStack(nil), wantMsg: "internal failure"},
		{name: "Error.Wrap(nil)", err: tpl.WithMessage("kept").Wrap(nil), wantMsg: "kept"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatalf("%s returned nil, want valid *errs.Error", tc.name)
			}
			var stdErr error = tc.err
			if stdErr.Error() == "" {
				t.Fatalf("%s returned empty Error() string", tc.name)
			}
			if tc.err.Code() != 100500 || tc.err.Kind() != errs.Internal {
				t.Errorf("got code=%d kind=%v, want 100500 internal", tc.err.Code(), tc.err.Kind())
			}
			if tc.err.Message() != tc.wantMsg {
				t.Errorf("Message() = %q, want %q", tc.err.Message(), tc.wantMsg)
			}
			if tc.err.Cause() != nil {
				t.Errorf("Cause() = %v, want nil", tc.err.Cause())
			}
		})
	}
}

type customDriverError struct {
	driver string
	detail string
}

func (e *customDriverError) Error() string {
	return fmt.Sprintf("%s: %s", e.driver, e.detail)
}

func TestErrorsIsByBusinessCodeAndCauseChain(t *testing.T) {
	tplA := errs.New(200404, errs.NotFound, "order not found")
	tplASameCode := errs.New(200404, errs.NotFound, "different default text")
	tplB := errs.New(200409, errs.Conflict, "order conflict")

	driverErr := &customDriverError{driver: "mysql", detail: "deadlock"}
	wrappedDriver := fmt.Errorf("exec query: %w", driverErr)
	bizA := tplA.Wrap(fmt.Errorf("load order: %w", io.EOF))
	bizWithDriver := tplB.Wrap(wrappedDriver)
	fmtWrapped := fmt.Errorf("handler: %w", bizA)

	if !errors.Is(bizA, tplA) {
		t.Error("errors.Is(bizA, tplA) = false, want true")
	}
	if !errors.Is(bizA, tplASameCode) {
		t.Error("errors.Is(bizA, tplASameCode) = false, want true (match by business code)")
	}
	if !errors.Is(tplA, bizA) {
		t.Error("errors.Is(tplA, bizA) = false, want true")
	}
	if !errors.Is(bizA, tplA.WithMessage("another message")) {
		t.Error("errors.Is(bizA, derivedSameCode) = false, want true")
	}
	if errors.Is(bizA, tplB) {
		t.Error("errors.Is(bizA, tplB) = true, want false")
	}
	if !errors.Is(fmtWrapped, tplA) {
		t.Error("errors.Is(fmtWrapped, tplA) = false, want true")
	}
	if !errors.Is(fmtWrapped, io.EOF) {
		t.Error("errors.Is(fmtWrapped, io.EOF) = false, want true (underlying cause chain broken)")
	}
	if errors.Unwrap(bizA) != bizA.Cause() {
		t.Errorf("errors.Unwrap(bizA) = %v, want %v", errors.Unwrap(bizA), bizA.Cause())
	}

	gotDriver, ok := errors.AsType[*customDriverError](fmt.Errorf("service: %w", bizWithDriver))
	if !ok {
		t.Fatal("errors.AsType failed to extract underlying *customDriverError")
	}
	if gotDriver != driverErr {
		t.Errorf("extracted driverErr = %v, want %v", gotDriver, driverErr)
	}
}

func TestErrorsAsAndFrom(t *testing.T) {
	tpl := errs.New(200401, errs.Unauthenticated, "authentication required")

	if got, ok := errs.From(nil); ok || got != nil {
		t.Errorf("From(nil) = (%v, %v), want (nil, false)", got, ok)
	}
	if got, ok := errs.From(errors.New("plain")); ok || got != nil {
		t.Errorf("From(plain) = (%v, %v), want (nil, false)", got, ok)
	}

	var tplAsErr error = tpl
	gotFromTpl, ok := errs.From(tplAsErr)
	if !ok || gotFromTpl == nil {
		t.Fatalf("From(tpl) = (%v, %v), want valid *Error", gotFromTpl, ok)
	}
	if gotFromTpl.Code() != 200401 || gotFromTpl.Kind() != errs.Unauthenticated || gotFromTpl.Message() != "authentication required" {
		t.Errorf("unexpected From(tpl): code=%d kind=%v msg=%q", gotFromTpl.Code(), gotFromTpl.Kind(), gotFromTpl.Message())
	}

	gotFromWrappedTpl, ok := errs.From(fmt.Errorf("middleware: %w", tplAsErr))
	if !ok || gotFromWrappedTpl.Code() != 200401 {
		t.Fatalf("From(fmtWrappedTpl) = (%v, %v), want code 200401", gotFromWrappedTpl, ok)
	}

	derived := tpl.WithMessage("token expired")
	wrapped := fmt.Errorf("auth: %w", derived)
	gotFromDerived, ok := errs.From(wrapped)
	if !ok || gotFromDerived != derived {
		t.Fatalf("From(wrapped) = (%v, %v), want %v", gotFromDerived, ok, derived)
	}
	if gotTpl, ok := errors.AsType[*errs.Template](wrapped); !ok || gotTpl != tpl {
		t.Errorf("errors.AsType[*errs.Template](wrapped) = %v, want %v", gotTpl, tpl)
	}
}

func TestErrorsJoinDepthFirstFirstMatch(t *testing.T) {
	tplA := errs.New(300001, errs.InvalidArgument, "first error")
	tplB := errs.New(300002, errs.Conflict, "second error")
	tplC := errs.New(300003, errs.Internal, "third error")

	errA := tplA.WithMessage("first detail")
	errB := tplB.WithMessage("second detail")
	errC := tplC.WithMessage("third detail")
	plain := errors.New("plain error")

	t.Run("flat join picks first business error", func(t *testing.T) {
		joined := errors.Join(errA, errB)
		if target, ok := errors.AsType[*errs.Error](joined); !ok || target != errA {
			t.Fatalf("errors.AsType[*errs.Error](Join(errA, errB)) = %v, want %v", target, errA)
		}
		if got, ok := errs.From(joined); !ok || got != errA {
			t.Fatalf("From(Join(errA, errB)) = (%v, %v), want %v", got, ok, errA)
		}
		if !errors.Is(joined, tplA) || !errors.Is(joined, tplB) {
			t.Error("errors.Is on joined error should match both tplA and tplB")
		}
	})

	t.Run("nested join follows depth-first first match", func(t *testing.T) {
		branch1 := errors.Join(plain, fmt.Errorf("inner: %w", errB))
		joined := errors.Join(branch1, errC)

		if target, ok := errors.AsType[*errs.Error](joined); !ok || target != errB {
			t.Fatalf("errors.AsType[*errs.Error](nestedJoin) = %v, want %v (depth-first)", target, errB)
		}
		if got, ok := errs.From(joined); !ok || got != errB {
			t.Fatalf("From(nestedJoin) = (%v, %v), want %v", got, ok, errB)
		}
	})

	t.Run("join starting with Template matches Template first", func(t *testing.T) {
		joined := errors.Join(tplA, errB)
		got, ok := errs.From(joined)
		if !ok || got.Code() != 300001 {
			t.Fatalf("From(Join(tplA, errB)) = (%v, %v), want code 300001", got, ok)
		}
	})
}

func captureOriginWithStack(tpl *errs.Template) *errs.Error {
	return tpl.WithStack()
}

func captureOriginWrapWithStack(tpl *errs.Template, cause error) *errs.Error {
	return tpl.WrapWithStack(cause)
}

func captureOriginErrorWithStack(err *errs.Error) *errs.Error {
	return err.WithStack()
}

func TestStackNotCapturedByDefault(t *testing.T) {
	tpl := errs.New(400001, errs.Internal, "internal error")
	plain := errors.New("root failure")

	cases := []struct {
		name string
		err  *errs.Error
	}{
		{name: "New", err: tpl.New()},
		{name: "WithMessage", err: tpl.WithMessage("msg")},
		{name: "WithMessagef", err: tpl.WithMessagef("msg %d", 1)},
		{name: "Wrap", err: tpl.Wrap(plain)},
		{name: "Wrapf", err: tpl.Wrapf(plain, "msg %d", 2)},
		{name: "Error.Wrap", err: tpl.New().Wrap(plain)},
	}

	for _, tc := range cases {
		if got := tc.err.Stack(); got != "" {
			t.Errorf("%s captured stack unexpectedly:\n%s", tc.name, got)
		}
	}
}

func TestExplicitStackCaptureTopFrameIsCaller(t *testing.T) {
	tpl := errs.New(400002, errs.Internal, "internal error")

	cases := []struct {
		name     string
		err      *errs.Error
		wantFunc string
	}{
		{
			name:     "Template.WithStack",
			err:      captureOriginWithStack(tpl),
			wantFunc: "captureOriginWithStack",
		},
		{
			name:     "Template.WrapWithStack",
			err:      captureOriginWrapWithStack(tpl, errors.New("db down")),
			wantFunc: "captureOriginWrapWithStack",
		},
		{
			name:     "Error.WithStack",
			err:      captureOriginErrorWithStack(tpl.New()),
			wantFunc: "captureOriginErrorWithStack",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stack := tc.err.Stack()
			if stack == "" {
				t.Fatal("expected non-empty stack trace")
			}
			firstLine, _, _ := strings.Cut(stack, "\n")
			if !strings.Contains(firstLine, tc.wantFunc) {
				t.Errorf("top stack frame = %q, want it to contain %q\nfull stack:\n%s", firstLine, tc.wantFunc, stack)
			}
			if strings.Contains(firstLine, "quay/errs.") {
				t.Errorf("top stack frame leaked internal errs frame: %q", firstLine)
			}
		})
	}
}

func TestStackPreservesInnermostOriginalStack(t *testing.T) {
	tplInner := errs.New(400010, errs.Unavailable, "db unavailable")
	tplMid := errs.New(400011, errs.Internal, "repo failed")
	tplOuter := errs.New(400012, errs.Internal, "service failed")

	inner := captureOriginWrapWithStack(tplInner, errors.New("connection refused"))
	originStack := inner.Stack()
	if !strings.Contains(originStack, "captureOriginWrapWithStack") {
		t.Fatalf("expected origin stack to contain captureOriginWrapWithStack, got:\n%s", originStack)
	}

	t.Run("WrapWithStack on stacked Error", func(t *testing.T) {
		outer := tplOuter.WrapWithStack(inner)
		if outer.Stack() != originStack {
			t.Errorf("outer stack overwrote innermost stack:\ngot:\n%s\nwant:\n%s", outer.Stack(), originStack)
		}
	})

	t.Run("WrapWithStack through fmt.Errorf %w", func(t *testing.T) {
		wrapped := fmt.Errorf("query users: %w", inner)
		outer := tplOuter.WrapWithStack(wrapped)
		if outer.Stack() != originStack {
			t.Errorf("outer stack overwrote innermost stack through %%w:\ngot:\n%s\nwant:\n%s", outer.Stack(), originStack)
		}
	})

	t.Run("Error.WithStack after plain Wrap", func(t *testing.T) {
		mid := tplMid.Wrap(inner)
		outer := mid.WithStack()
		if outer.Stack() != originStack {
			t.Errorf("mid.WithStack() overwrote innermost stack:\ngot:\n%s\nwant:\n%s", outer.Stack(), originStack)
		}
	})

	t.Run("WrapWithStack across multiple layers", func(t *testing.T) {
		mid := tplMid.Wrap(inner)
		outer := tplOuter.WrapWithStack(mid)
		if outer.Stack() != originStack {
			t.Errorf("multi-layer WrapWithStack overwrote innermost stack:\ngot:\n%s\nwant:\n%s", outer.Stack(), originStack)
		}
	})

	t.Run("WrapWithStack on errors.Join containing stacked Error", func(t *testing.T) {
		joined := errors.Join(errors.New("unrelated"), inner)
		outer := tplOuter.WrapWithStack(joined)
		if outer.Stack() != originStack {
			t.Errorf("WrapWithStack on errors.Join overwrote innermost stack:\ngot:\n%s\nwant:\n%s", outer.Stack(), originStack)
		}
	})

	t.Run("re-calling WithStack on already stacked Error", func(t *testing.T) {
		reStacked := inner.WithStack()
		if reStacked.Stack() != originStack {
			t.Errorf("inner.WithStack() overwrote original stack:\ngot:\n%s\nwant:\n%s", reStacked.Stack(), originStack)
		}
	})

	t.Run("Error with own stack wrapping deeper stacked Error keeps innermost", func(t *testing.T) {
		outer := tplOuter.WithStack().Wrap(inner)
		if outer.Stack() != originStack {
			t.Errorf("outer.Stack() did not return innermost stack:\ngot:\n%s\nwant:\n%s", outer.Stack(), originStack)
		}
	})
}

func TestSlogLogValuerStructuredDiagnostics(t *testing.T) {
	var _ slog.LogValuer = (*errs.Template)(nil)
	var _ slog.LogValuer = (*errs.Error)(nil)

	decodeLog := func(t *testing.T, v any) map[string]any {
		t.Helper()
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		logger.Error("request failed", "err", v)

		var record map[string]any
		if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
			t.Fatalf("failed to unmarshal slog JSON %q: %v", buf.String(), err)
		}
		errObj, ok := record["err"].(map[string]any)
		if !ok {
			t.Fatalf("expected record.err to be JSON object, got %T (%v) in %s", record["err"], record["err"], buf.String())
		}
		return errObj
	}

	t.Run("full business error with cause and stack", func(t *testing.T) {
		tpl := errs.New(500500, errs.Internal, "internal service error")
		cause := errors.New("pq: password authentication failed for user admin")
		bizErr := captureOriginWrapWithStack(tpl, cause)

		got := decodeLog(t, bizErr)

		if got["code"] != float64(500500) {
			t.Errorf("err.code = %v, want 500500", got["code"])
		}
		if got["kind"] != "internal" {
			t.Errorf("err.kind = %v, want %q", got["kind"], "internal")
		}
		if got["message"] != "internal service error" {
			t.Errorf("err.message = %v, want %q", got["message"], "internal service error")
		}
		if got["cause"] != cause.Error() {
			t.Errorf("err.cause = %v, want %q", got["cause"], cause.Error())
		}
		stack, ok := got["stack"].(string)
		if !ok || !strings.Contains(stack, "captureOriginWrapWithStack") {
			t.Errorf("err.stack = %q, want stack containing captureOriginWrapWithStack", stack)
		}
	})

	t.Run("business error without cause or stack omits optional fields", func(t *testing.T) {
		tpl := errs.New(500400, errs.InvalidArgument, "invalid email")
		got := decodeLog(t, tpl.New())

		if got["code"] != float64(500400) || got["kind"] != "invalid_argument" || got["message"] != "invalid email" {
			t.Errorf("unexpected core fields: %v", got)
		}
		if _, exists := got["cause"]; exists {
			t.Errorf("expected cause to be omitted when nil, got %v", got["cause"])
		}
		if _, exists := got["stack"]; exists {
			t.Errorf("expected stack to be omitted when not captured, got %v", got["stack"])
		}
	})

	t.Run("wrapped outer error logs innermost stack", func(t *testing.T) {
		innerTpl := errs.New(500503, errs.Unavailable, "db unavailable")
		outerTpl := errs.New(500500, errs.Internal, "order creation failed")
		inner := captureOriginWrapWithStack(innerTpl, errors.New("dial tcp timeout"))
		outer := outerTpl.Wrap(inner)

		got := decodeLog(t, outer)
		stack, ok := got["stack"].(string)
		if !ok || stack != inner.Stack() {
			t.Errorf("outer slog stack = %q, want innermost stack %q", stack, inner.Stack())
		}
	})

	t.Run("Template logs structured code, kind, message", func(t *testing.T) {
		tpl := errs.New(500404, errs.NotFound, "resource not found")
		got := decodeLog(t, tpl)

		if got["code"] != float64(500404) || got["kind"] != "not_found" || got["message"] != "resource not found" {
			t.Errorf("unexpected Template log fields: %v", got)
		}
		if _, exists := got["cause"]; exists {
			t.Errorf("Template should not log cause, got %v", got["cause"])
		}
		if _, exists := got["stack"]; exists {
			t.Errorf("Template should not log stack, got %v", got["stack"])
		}
	})
}

func TestSingleLineErrorSummaryAndPublicMessageIsolation(t *testing.T) {
	sensitiveRaw := "pq: password=supersecret connection refused\ndetail: host=10.0.0.5"
	rawErr := errors.Join(errors.New(sensitiveRaw), errors.New("second line error"))

	tpl := errs.New(600500, errs.Internal, "service temporarily unavailable")
	bizErr := tpl.WrapWithStack(rawErr)

	errStr := bizErr.Error()
	if strings.ContainsAny(errStr, "\r\n") {
		t.Errorf("Error() must be single-line, got:\n%s", errStr)
	}
	if strings.Contains(errStr, "TestSingleLineErrorSummaryAndPublicMessageIsolation") {
		t.Errorf("Error() must not embed stack trace, got: %s", errStr)
	}

	if bizErr.Message() != "service temporarily unavailable" {
		t.Errorf("Message() = %q, want %q", bizErr.Message(), "service temporarily unavailable")
	}
	if strings.Contains(bizErr.Message(), "supersecret") || strings.Contains(bizErr.Message(), "10.0.0.5") {
		t.Errorf("Message() leaked raw cause text: %q", bizErr.Message())
	}

	emptyMsgTpl := errs.New(600501, errs.Internal, "")
	wrappedEmpty := emptyMsgTpl.Wrap(errors.New("secret internal db detail"))
	if wrappedEmpty.Message() != "" {
		t.Errorf("empty-message template Wrap() exposed Message() = %q, want empty string", wrappedEmpty.Message())
	}
	if strings.ContainsAny(wrappedEmpty.Error(), "\r\n") {
		t.Errorf("empty-message Error() must stay single-line, got %q", wrappedEmpty.Error())
	}

	multiTpl := errs.New(600400, errs.InvalidArgument, "line one\nline two")
	if strings.ContainsAny(multiTpl.Error(), "\r\n") {
		t.Errorf("Template.Error() with newline message must be single-line, got %q", multiTpl.Error())
	}
	if strings.ContainsAny(multiTpl.New().Error(), "\r\n") {
		t.Errorf("Error.Error() with newline message must be single-line, got %q", multiTpl.New().Error())
	}
}
