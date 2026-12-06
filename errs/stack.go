package errs

import (
	"fmt"
	"runtime"
	"strings"
)

const maxStackDepth = 32

func captureStack(skip int) string {
	var pcs [maxStackDepth]uintptr
	n := runtime.Callers(skip, pcs[:])
	if n == 0 {
		return ""
	}
	frames := runtime.CallersFrames(pcs[:n])
	var b strings.Builder
	for {
		frame, more := frames.Next()
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s\n\t%s:%d", frame.Function, frame.File, frame.Line)
		if !more {
			break
		}
	}
	return b.String()
}

// innermostStack 按后序遍历 err 的解包链（同时支持单错误和多错误 Unwrap），
// 返回最内层非空的堆栈信息。
func innermostStack(err error) string {
	if err == nil {
		return ""
	}
	if u, ok := err.(interface{ Unwrap() error }); ok {
		if s := innermostStack(u.Unwrap()); s != "" {
			return s
		}
	} else if u, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range u.Unwrap() {
			if s := innermostStack(child); s != "" {
				return s
			}
		}
	}
	if e, ok := err.(*Error); ok && e != nil && e.stack != "" {
		return e.stack
	}
	return ""
}
