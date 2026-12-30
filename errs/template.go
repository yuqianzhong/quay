package errs

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"
)

var businessCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)

// Template 表示不可变、可在包级并发安全复用的错误模板，包含稳定的业务错误码、
// 与传输协议无关的错误类别以及默认可公开消息。
type Template struct {
	code    string
	kind    Kind
	message string
}

// New 创建不可变的错误模板。业务错误码采用 domain.error_name 格式，
// 两段均以小写英文字母开头，后续只允许小写英文字母、数字和下划线。
// 业务错误码格式无效或错误类别未定义时立即 panic。
func New(code string, kind Kind, message string) *Template {
	if !businessCodePattern.MatchString(code) {
		panic(fmt.Sprintf("errs: invalid business code %q, want domain.error_name", code))
	}
	if !kind.Valid() {
		panic(fmt.Sprintf("errs: undefined error kind %d", kind))
	}
	return &Template{
		code:    code,
		kind:    kind,
		message: message,
	}
}

// Code 返回错误模板稳定的业务错误码。
func (t *Template) Code() string {
	if t == nil {
		return ""
	}
	return t.code
}

// Kind 返回错误模板与传输协议无关的错误类别。
func (t *Template) Kind() Kind {
	if t == nil {
		return 0
	}
	return t.kind
}

// Message 返回错误模板默认面向外部调用方的可公开消息。
func (t *Template) Message() string {
	if t == nil {
		return ""
	}
	return t.message
}

// Error 返回错误模板的单行可读摘要。
func (t *Template) Error() string {
	if t == nil {
		return ""
	}
	return formatErrorSummary(t.code, t.kind, t.message, nil)
}

// Is 报告 target 是否与 t 具有相同的业务错误码。
func (t *Template) Is(target error) bool {
	if t == nil || target == nil {
		return false
	}
	return matchBusinessCode(t.code, target)
}

// As 支持通过 errors.As 或 From 将直接作为 error 返回的 *Template 转换为 *Error。
func (t *Template) As(target any) bool {
	if t == nil {
		return false
	}
	if ptr, ok := target.(**Error); ok && ptr != nil {
		*ptr = t.New()
		return true
	}
	return false
}

// LogValue 实现 slog.LogValuer，输出错误模板的结构化诊断信息。
func (t *Template) LogValue() slog.Value {
	if t == nil {
		return slog.Value{}
	}
	return slog.GroupValue(
		slog.String("code", t.code),
		slog.String("kind", t.kind.String()),
		slog.String("message", t.message),
	)
}

func matchBusinessCode(code string, target error) bool {
	switch v := target.(type) {
	case *Template:
		return v != nil && code == v.code
	case *Error:
		return v != nil && code == v.code
	default:
		return false
	}
}

func (t *Template) derive(message string, cause error, stack string) *Error {
	if t == nil {
		panic("errs: nil template")
	}
	return &Error{
		template: t,
		code:     t.code,
		kind:     t.kind,
		message:  message,
		cause:    cause,
		stack:    stack,
	}
}

// New 从错误模板派生一个单次请求或操作作用域的业务错误 Error，默认不采集堆栈。
func (t *Template) New() *Error {
	return t.derive(t.Message(), nil, "")
}

// WithMessage 从错误模板派生一个携带覆写后可公开消息的业务错误 Error。
func (t *Template) WithMessage(message string) *Error {
	return t.derive(message, nil, "")
}

// WithMessagef 从错误模板派生一个携带格式化可公开消息的业务错误 Error。
func (t *Template) WithMessagef(format string, args ...any) *Error {
	return t.derive(fmt.Sprintf(format, args...), nil, "")
}

// WithParams 从错误模板派生一个携带可公开插值参数的业务错误 [Error]。
func (t *Template) WithParams(params map[string]any) *Error {
	return t.New().WithParams(params)
}

// Wrap 从错误模板派生一个包装 err 作为底层原始错误的业务错误 Error。
// 传入 nil 时仍会返回底层原始错误为 nil 的有效非 nil *Error。
func (t *Template) Wrap(err error) *Error {
	return t.derive(t.Message(), err, "")
}

// Wrapf 从错误模板派生一个包装 err 且携带格式化可公开消息的业务错误 Error。
// 传入 nil 时仍会返回底层原始错误为 nil 的有效非 nil *Error。
func (t *Template) Wrapf(err error, format string, args ...any) *Error {
	return t.derive(fmt.Sprintf(format, args...), err, "")
}

// WithStack 从错误模板派生一个业务错误 Error，并在调用点显式采集堆栈。
func (t *Template) WithStack() *Error {
	return t.derive(t.Message(), nil, captureStack(3))
}

// WrapWithStack 从错误模板派生一个包装 err 的业务错误 Error，并在调用点显式采集堆栈。
// 若 err 的错误链中已包含堆栈，则保留最内层的原始堆栈而不覆盖。
// 传入 nil 时仍会返回底层原始错误为 nil 的有效非 nil *Error。
func (t *Template) WrapWithStack(err error) *Error {
	var stack string
	if innermostStack(err) == "" {
		stack = captureStack(3)
	}
	return t.derive(t.Message(), err, stack)
}

func formatErrorSummary(code string, kind Kind, message string, cause error) string {
	msg := singleLine(message)
	var b strings.Builder
	fmt.Fprintf(&b, "[%s %s]", code, kind)
	if msg != "" {
		b.WriteByte(' ')
		b.WriteString(msg)
	}
	if cause != nil {
		b.WriteString(": ")
		b.WriteString(singleLine(cause.Error()))
	}
	return b.String()
}

func singleLine(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "; ")
	s = strings.ReplaceAll(s, "\r", "; ")
	s = strings.ReplaceAll(s, "\n", "; ")
	return s
}
