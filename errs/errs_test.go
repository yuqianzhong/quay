package errs_test

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"reflect"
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
	tpl := errs.New("user.not_found", errs.NotFound, "user not found")

	if got := tpl.Code(); got != "user.not_found" {
		t.Errorf("Code() = %q, want user.not_found", got)
	}
	if got := tpl.Kind(); got != errs.NotFound {
		t.Errorf("Kind() = %v, want %v", got, errs.NotFound)
	}
	if got := tpl.Message(); got != "user not found" {
		t.Errorf("Message() = %q, want %q", got, "user not found")
	}

	var err error = tpl
	if got := err.Error(); got != "[user.not_found not_found] user not found" {
		t.Errorf("Error() = %q, want %q", got, "[user.not_found not_found] user not found")
	}
}

func TestTemplateConcurrentReuse(t *testing.T) {
	tpl := errs.New("resource.already_exists", errs.Conflict, "resource already exists")

	const workers = 32
	const iterations = 100
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for range iterations {
				if tpl.Code() != "resource.already_exists" || tpl.Kind() != errs.Conflict || tpl.Message() != "resource already exists" {
					t.Errorf("unexpected template values: code=%q kind=%v msg=%q", tpl.Code(), tpl.Kind(), tpl.Message())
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
		code string
		kind errs.Kind
	}{
		{name: "empty", code: "", kind: errs.InvalidArgument},
		{name: "missing domain", code: ".invalid", kind: errs.InvalidArgument},
		{name: "missing name", code: "auth.", kind: errs.InvalidArgument},
		{name: "missing dot", code: "auth_invalid", kind: errs.InvalidArgument},
		{name: "extra dot", code: "auth.token.invalid", kind: errs.InvalidArgument},
		{name: "uppercase", code: "Auth.invalid", kind: errs.InvalidArgument},
		{name: "leading digit", code: "2fa.invalid", kind: errs.InvalidArgument},
		{name: "leading underscore", code: "auth._invalid", kind: errs.InvalidArgument},
		{name: "hyphen", code: "auth.invalid-token", kind: errs.InvalidArgument},
		{name: "trailing newline", code: "auth.invalid\n", kind: errs.InvalidArgument},
		{name: "zero kind", code: "request.invalid", kind: 0},
		{name: "undefined kind", code: "request.invalid", kind: errs.Kind(99)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r == nil {
					t.Fatalf("errs.New(%q, %v, ...) expected panic, got none", tc.code, tc.kind)
				}
			}()
			_ = errs.New(tc.code, tc.kind, "msg")
		})
	}
}

func TestTemplateDerivationWithoutPollution(t *testing.T) {
	tpl := errs.New("request.invalid", errs.InvalidArgument, "invalid request")
	rootCause := errors.New("db syntax error")

	e1 := tpl.New()
	if e1 == nil {
		t.Fatal("tpl.New() returned nil")
	}
	if e1.Code() != "request.invalid" || e1.Kind() != errs.InvalidArgument || e1.Message() != "invalid request" || e1.Cause() != nil {
		t.Errorf("unexpected e1: code=%q kind=%v msg=%q cause=%v", e1.Code(), e1.Kind(), e1.Message(), e1.Cause())
	}

	e2 := tpl.WithMessage("email is required")
	if e2.Code() != "request.invalid" || e2.Kind() != errs.InvalidArgument || e2.Message() != "email is required" || e2.Cause() != nil {
		t.Errorf("unexpected e2: code=%q kind=%v msg=%q cause=%v", e2.Code(), e2.Kind(), e2.Message(), e2.Cause())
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
	if e6 == nil || e6.Code() != "request.invalid" || e6.Stack() == "" {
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

	if tpl.Code() != "request.invalid" || tpl.Kind() != errs.InvalidArgument || tpl.Message() != "invalid request" {
		t.Errorf("template was polluted: code=%q kind=%v msg=%q", tpl.Code(), tpl.Kind(), tpl.Message())
	}
}

func TestWithParamsMergesWithoutMutatingTemplateOrError(t *testing.T) {
	tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
	input := map[string]any{"max_mb": 100, "unit": "MB"}
	base := tpl.WithParams(input).WithMessage("size limit exceeded").Wrap(io.EOF).WithStack()
	input["max_mb"] = 0
	updated := base.WithParams(map[string]any{"max_mb": 50, "retry": false})
	delete(updated.Params(), "unit")

	if got := updated.Params(); len(got) != 3 || got["max_mb"] != 50 || got["unit"] != "MB" || got["retry"] != false {
		t.Fatalf("merged params = %#v", got)
	}
	if got := base.Params(); len(got) != 2 || got["max_mb"] != 100 || got["unit"] != "MB" {
		t.Fatalf("original params changed: %#v", got)
	}
	if tpl.New().Params() != nil {
		t.Fatal("params leaked to a new error")
	}
	if !errors.Is(updated, tpl) || !errors.Is(updated, io.EOF) || updated.Message() != "size limit exceeded" || updated.Stack() != base.Stack() {
		t.Fatalf("WithParams lost error details: %v", updated)
	}
}

func TestWithParamsIsolatesNestedValuesAcrossRequests(t *testing.T) {
	tpl := errs.New("client.unsupported_version", errs.PreconditionFailed, "upgrade required")
	versions := []string{"0.2.0"}
	platform := map[string]any{"versions": versions}
	base := tpl.WithParams(map[string]any{"platforms": []any{platform}})
	versions[0] = "changed"
	delete(platform, "versions")

	want := []any{map[string]any{"versions": []string{"0.2.0"}}}
	var wg sync.WaitGroup
	for id := range 32 {
		wg.Go(func() {
			derived := base.WithParams(map[string]any{"id": id})
			params := derived.Params()
			if !reflect.DeepEqual(params["platforms"], want) || params["id"] != id {
				t.Errorf("request %d got %#v", id, params)
				return
			}
			params["platforms"].([]any)[0].(map[string]any)["versions"].([]string)[0] = "modified"
		})
	}
	wg.Wait()
	if got := base.Params(); len(got) != 1 || !reflect.DeepEqual(got["platforms"], want) {
		t.Fatalf("request modified shared params: %#v", got)
	}
}

func TestParamsPreserveTypedJSONValues(t *testing.T) {
	type limit struct {
		Names [1][]string
		Max   *int
	}
	maxMB := 100
	names := []string{"image"}
	tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
	err := tpl.WithParams(map[string]any{"limit": limit{Names: [1][]string{names}, Max: &maxMB}})
	maxMB = 0
	names[0] = "changed"
	got, ok := err.Params()["limit"].(limit)
	if !ok || *got.Max != 100 || got.Names[0][0] != "image" {
		t.Fatalf("limit = %#v, want 100 MB for image", got)
	}
}

func TestParamsIsolatePrivateStorageAndMapKeys(t *testing.T) {
	type details struct {
		Names []string
	}
	type limits struct {
		details
		Max *big.Int
	}
	key := "images"
	input := limits{Names: []string{"png"}, Max: big.NewInt(100)}
	tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
	err := tpl.WithParams(map[string]any{"limits": map[*string]limits{&key: input}})
	key = "changed"
	input.Names[0] = "changed"
	input.Max.SetInt64(10)

	for range 2 {
		got, ok := err.Params()["limits"].(map[*string]limits)
		if !ok || len(got) != 1 {
			t.Fatalf("unexpected limits: %#v", got)
		}
		for name, limit := range got {
			if *name != "images" || limit.Names[0] != "png" || limit.Max.Int64() != 100 {
				t.Fatalf("got %q, %v, %v, want images, [png], 100", *name, limit.Names, limit.Max)
			}
			*name = "modified"
			limit.Names[0] = "modified"
			limit.Max.SetInt64(50)
		}
	}
}

type publicLimit struct {
	Unit string
	max  []int
}

func (l publicLimit) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{"unit": l.Unit, "max": l.max})
}

func TestParamsPreserveCustomJSONWithPrivateState(t *testing.T) {
	limit := publicLimit{Unit: "MB", max: []int{100}}
	tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
	err := tpl.WithParams(map[string]any{"limit": limit})
	limit.max[0] = 0
	data, marshalErr := json.Marshal(err.Params())
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got["limit"], map[string]any{"unit": "MB", "max": []any{float64(100)}}) {
		t.Fatalf("params = %s", data)
	}
}

func TestWithParamsRejectsCyclesBeforeLogging(t *testing.T) {
	params := map[string]any{}
	params["self"] = params
	tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
	base := tpl.WithParams(map[string]any{"max_mb": 100})
	got := base.WithParams(params).Params()
	if len(got) != 1 || got["max_mb"] != 100 {
		t.Fatal("cyclic params should be ignored without changing earlier params")
	}
}

func TestTemplateConcurrentDerivationsIsolated(t *testing.T) {
	tpl := errs.New("user.not_found", errs.NotFound, "not found")

	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(id int) {
			defer wg.Done()
			msg := fmt.Sprintf("item %d not found", id)
			cause := fmt.Errorf("cause-%d", id)
			derived := tpl.Wrapf(cause, "%s", msg)
			if derived.Code() != "user.not_found" || derived.Message() != msg || derived.Cause() != cause {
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
	tpl := errs.New("common.internal_error", errs.Internal, "internal failure")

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
			if tc.err.Code() != "common.internal_error" || tc.err.Kind() != errs.Internal {
				t.Errorf("got code=%q kind=%v, want common.internal_error internal", tc.err.Code(), tc.err.Kind())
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
	tplA := errs.New("order.not_found", errs.NotFound, "order not found")
	tplASameCode := errs.New("order.not_found", errs.Conflict, "different default text")
	tplB := errs.New("user.not_found", errs.NotFound, "user not found")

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
	tpl := errs.New("auth.required", errs.Unauthenticated, "authentication required")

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
	if gotFromTpl.Code() != "auth.required" || gotFromTpl.Kind() != errs.Unauthenticated || gotFromTpl.Message() != "authentication required" {
		t.Errorf("unexpected From(tpl): code=%q kind=%v msg=%q", gotFromTpl.Code(), gotFromTpl.Kind(), gotFromTpl.Message())
	}

	gotFromWrappedTpl, ok := errs.From(fmt.Errorf("middleware: %w", tplAsErr))
	if !ok || gotFromWrappedTpl.Code() != "auth.required" {
		t.Fatalf("From(fmtWrappedTpl) = (%v, %v), want code auth.required", gotFromWrappedTpl, ok)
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
	tplA := errs.New("request.first", errs.InvalidArgument, "first error")
	tplB := errs.New("request.second", errs.Conflict, "second error")
	tplC := errs.New("request.third", errs.Internal, "third error")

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
		if !ok || got.Code() != "request.first" {
			t.Fatalf("From(Join(tplA, errB)) = (%v, %v), want code request.first", got, ok)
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
	tpl := errs.New("common.internal_error", errs.Internal, "internal error")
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
	tpl := errs.New("common.internal_error", errs.Internal, "internal error")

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
	tplInner := errs.New("db.unavailable", errs.Unavailable, "db unavailable")
	tplMid := errs.New("repo.failed", errs.Internal, "repo failed")
	tplOuter := errs.New("service.failed", errs.Internal, "service failed")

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

	t.Run("params are structured and isolated from log handlers", func(t *testing.T) {
		tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
		bizErr := tpl.WithParams(map[string]any{"max_mb": 100})
		got := decodeLog(t, bizErr)
		if !reflect.DeepEqual(got["params"], map[string]any{"max_mb": float64(100)}) {
			t.Fatalf("err.params = %#v", got["params"])
		}
		for _, attr := range bizErr.LogValue().Group() {
			if attr.Key == "params" {
				clear(attr.Value.Any().(jsontext.Value))
			}
		}
		if bizErr.Params()["max_mb"] != 100 {
			t.Fatal("log handler changed error params")
		}
	})

	t.Run("unencodable params are omitted", func(t *testing.T) {
		tpl := errs.New("upload.too_large", errs.InvalidArgument, "file too large")
		got := decodeLog(t, tpl.WithParams(map[string]any{"max_mb": make(chan int)}))
		if params, exists := got["params"]; exists {
			t.Fatalf("expected err.params to be omitted, got %#v", params)
		}
	})

	t.Run("full business error with cause and stack", func(t *testing.T) {
		tpl := errs.New("common.internal_error", errs.Internal, "internal service error")
		cause := errors.New("pq: password authentication failed for user admin")
		bizErr := captureOriginWrapWithStack(tpl, cause)

		got := decodeLog(t, bizErr)

		if got["code"] != "common.internal_error" {
			t.Errorf("err.code = %v, want common.internal_error", got["code"])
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
		tpl := errs.New("user.invalid_email", errs.InvalidArgument, "invalid email")
		got := decodeLog(t, tpl.New())

		if got["code"] != "user.invalid_email" || got["kind"] != "invalid_argument" || got["message"] != "invalid email" {
			t.Errorf("unexpected core fields: %v", got)
		}
		if _, exists := got["params"]; exists {
			t.Errorf("expected params to be omitted when empty, got %v", got["params"])
		}
		if _, exists := got["cause"]; exists {
			t.Errorf("expected cause to be omitted when nil, got %v", got["cause"])
		}
		if _, exists := got["stack"]; exists {
			t.Errorf("expected stack to be omitted when not captured, got %v", got["stack"])
		}
	})

	t.Run("wrapped outer error logs innermost stack", func(t *testing.T) {
		innerTpl := errs.New("db.unavailable", errs.Unavailable, "db unavailable")
		outerTpl := errs.New("common.internal_error", errs.Internal, "order creation failed")
		inner := captureOriginWrapWithStack(innerTpl, errors.New("dial tcp timeout"))
		outer := outerTpl.Wrap(inner)

		got := decodeLog(t, outer)
		stack, ok := got["stack"].(string)
		if !ok || stack != inner.Stack() {
			t.Errorf("outer slog stack = %q, want innermost stack %q", stack, inner.Stack())
		}
	})

	t.Run("Template logs structured code, kind, message", func(t *testing.T) {
		tpl := errs.New("resource.not_found", errs.NotFound, "resource not found")
		got := decodeLog(t, tpl)

		if got["code"] != "resource.not_found" || got["kind"] != "not_found" || got["message"] != "resource not found" {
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

	tpl := errs.New("service.unavailable", errs.Internal, "service temporarily unavailable")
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

	emptyMsgTpl := errs.New("service.internal", errs.Internal, "")
	wrappedEmpty := emptyMsgTpl.Wrap(errors.New("secret internal db detail"))
	if wrappedEmpty.Message() != "" {
		t.Errorf("empty-message template Wrap() exposed Message() = %q, want empty string", wrappedEmpty.Message())
	}
	if strings.ContainsAny(wrappedEmpty.Error(), "\r\n") {
		t.Errorf("empty-message Error() must stay single-line, got %q", wrappedEmpty.Error())
	}

	multiTpl := errs.New("api_v2.invalid_field2", errs.InvalidArgument, "line one\nline two")
	if strings.ContainsAny(multiTpl.Error(), "\r\n") {
		t.Errorf("Template.Error() with newline message must be single-line, got %q", multiTpl.Error())
	}
	if strings.ContainsAny(multiTpl.New().Error(), "\r\n") {
		t.Errorf("Error.Error() with newline message must be single-line, got %q", multiTpl.New().Error())
	}
}
