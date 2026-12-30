package errs

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
)

// Error 表示从错误模板派生的单次请求或操作作用域的业务错误实例。
// 它包含稳定的业务错误码、与传输协议无关的错误类别、安全的可公开消息、
// 可选的插值参数、底层原始错误和显式采集的堆栈。
type Error struct {
	template *Template
	code     string
	kind     Kind
	message  string
	params   map[string]any
	cause    error
	stack    string
}

// Code 返回稳定的业务错误码。
func (e *Error) Code() string {
	if e == nil {
		return ""
	}
	return e.code
}

// Kind 返回与传输协议无关的错误类别。
func (e *Error) Kind() Kind {
	if e == nil {
		return 0
	}
	return e.kind
}

// Message 返回面向外部调用方的可公开消息，绝不会自动暴露底层原始错误文本。
func (e *Error) Message() string {
	if e == nil {
		return ""
	}
	return e.message
}

// Params 返回可公开的插值参数副本，未设置参数时返回 nil。
// 若参数包含无法通过 JSON 无损还原的私有字段，该参数以 jsontext.Value 形式返回。
func (e *Error) Params() map[string]any {
	if e == nil {
		return nil
	}
	return cloneParams(e.params)
}

// Cause 返回该业务错误包装的底层原始错误（如有）。
func (e *Error) Cause() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Stack 返回错误链中最内层采集的堆栈信息；若未显式采集堆栈则返回空字符串。
func (e *Error) Stack() string {
	if e == nil {
		return ""
	}
	return innermostStack(e)
}

// Error 返回业务错误的单行可读摘要。
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return formatErrorSummary(e.code, e.kind, e.message, e.cause)
}

// Unwrap 返回底层原始错误，以保持与标准库错误链的互操作性。
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Is 报告 target 是否与 e 具有相同的业务错误码。
func (e *Error) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	return matchBusinessCode(e.code, target)
}

// As 支持通过 errors.As 从 *Error 中提取来源错误模板 *Template。
func (e *Error) As(target any) bool {
	if e == nil {
		return false
	}
	if ptr, ok := target.(**Template); ok && ptr != nil && e.template != nil {
		*ptr = e.template
		return true
	}
	return false
}

// LogValue 实现 slog.LogValuer，输出结构化诊断属性
// （code、kind、message，以及可选的 params、cause 和 stack）。
// params 使用独立的 [jsontext.Value]，编码失败时省略。
func (e *Error) LogValue() slog.Value {
	if e == nil {
		return slog.Value{}
	}
	attrs := make([]slog.Attr, 0, 6)
	attrs = append(attrs,
		slog.String("code", e.code),
		slog.String("kind", e.kind.String()),
		slog.String("message", e.message),
	)
	if len(e.params) > 0 {
		if data, err := json.Marshal(e.Params()); err == nil {
			attrs = append(attrs, slog.Any("params", jsontext.Value(data)))
		}
	}
	if e.cause != nil {
		attrs = append(attrs, slog.String("cause", e.cause.Error()))
	}
	if stack := e.Stack(); stack != "" {
		attrs = append(attrs, slog.String("stack", stack))
	}
	return slog.GroupValue(attrs...)
}

// From 使用标准库 errors.AsType 的深度优先首次匹配语义，从 err 错误树中提取首个 *Error。
// 若直接返回了作为 error 使用的 *Template，会自动将其转换为业务错误 *Error。
func From(err error) (*Error, bool) {
	if err == nil {
		return nil, false
	}
	if target, ok := errors.AsType[*Error](err); ok && target != nil {
		return target, true
	}
	return nil, false
}

// WithMessage 返回覆写可公开消息后的新 Error 副本。
func (e *Error) WithMessage(message string) *Error {
	if e == nil {
		panic("errs: nil error")
	}
	cp := *e
	cp.message = message
	return &cp
}

// WithMessagef 返回携带格式化可公开消息后的新 Error 副本。
func (e *Error) WithMessagef(format string, args ...any) *Error {
	if e == nil {
		panic("errs: nil error")
	}
	cp := *e
	cp.message = fmt.Sprintf(format, args...)
	return &cp
}

// WithParams 返回合并可公开插值参数后的新 Error 副本，同名键以本次传入的值为准。
// 参数应为可编码为 JSON 的数据，传入后可独立修改原映射及其嵌套的映射和切片。
// 若本次参数包含循环引用，则忽略本次传入的参数。
func (e *Error) WithParams(params map[string]any) *Error {
	if e == nil {
		panic("errs: nil error")
	}
	cp := *e
	if merged := cloneParams(params); merged != nil {
		for k, v := range e.params {
			if _, exists := merged[k]; !exists {
				merged[k] = v
			}
		}
		cp.params = merged
	}
	return &cp
}

// Wrap 返回将 err 包装为底层原始错误的新 Error 副本。
// 传入 nil 时仍会返回底层原始错误为 nil 的有效非 nil *Error。
func (e *Error) Wrap(err error) *Error {
	if e == nil {
		panic("errs: nil error")
	}
	cp := *e
	cp.cause = err
	return &cp
}

// WithStack 返回显式采集堆栈后的新 Error 副本。
// 若错误链中已包含堆栈，则保留最内层的原始堆栈而不覆盖。
func (e *Error) WithStack() *Error {
	if e == nil {
		panic("errs: nil error")
	}
	cp := *e
	if innermostStack(e) == "" {
		cp.stack = captureStack(3)
	}
	return &cp
}
