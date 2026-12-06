package httpx

import "net/http"

// ResponseWriter 包装标准 http.ResponseWriter，记录响应头写出状态、最终 HTTP 状态码与
// 响应体字节数，并通过 Unwrap 保持与 http.ResponseController 及 http.Flusher 的兼容。
// 实例仅限单次请求内使用，非并发安全。
type ResponseWriter struct {
	w             http.ResponseWriter
	headerWritten bool
	statusCode    int
	bytesWritten  int
}

// WrapResponseWriter 将 w 包装为 ResponseWriter。
// 若 w 本身已是 *ResponseWriter 则直接复用；若 w 为 nil 则返回 nil。
func WrapResponseWriter(w http.ResponseWriter) *ResponseWriter {
	if w == nil {
		return nil
	}
	if rw, ok := w.(*ResponseWriter); ok {
		return rw
	}
	return &ResponseWriter{w: w}
}

// Header 返回底层响应头映射。
func (w *ResponseWriter) Header() http.Header {
	return w.w.Header()
}

// WriteHeader 写出响应状态码。
// 除 101 以外的 1xx 临时状态码直接透传而不标记响应头已提交；
// 最终状态码仅记录并透传首次调用，后续重复调用将被忽略。
func (w *ResponseWriter) WriteHeader(statusCode int) {
	if statusCode >= 100 && statusCode <= 199 && statusCode != http.StatusSwitchingProtocols {
		w.w.WriteHeader(statusCode)
		return
	}
	if w.headerWritten {
		return
	}
	w.headerWritten = true
	w.statusCode = statusCode
	w.w.WriteHeader(statusCode)
}

// Write 写出响应体字节并累计已写出字节数。
// 若尚未显式调用 WriteHeader，则按 net/http 约定隐式记录 200 状态码。
func (w *ResponseWriter) Write(p []byte) (int, error) {
	if !w.headerWritten {
		w.headerWritten = true
		w.statusCode = http.StatusOK
	}
	n, err := w.w.Write(p)
	w.bytesWritten += n
	return n, err
}

// Flush 实现 http.Flusher，若底层响应写入器支持刷新则触发刷新并标记响应头已写出。
func (w *ResponseWriter) Flush() {
	_ = w.FlushError()
}

// FlushError 通过标准 http.ResponseController 刷新底层响应。
// 若底层不支持刷新则返回 http.ErrNotSupported 且不改变响应头写出标记。
func (w *ResponseWriter) FlushError() error {
	if err := http.NewResponseController(w.w).Flush(); err != nil {
		return err
	}
	if !w.headerWritten {
		w.headerWritten = true
		w.statusCode = http.StatusOK
	}
	return nil
}

// Unwrap 返回被包装的底层 http.ResponseWriter，供 http.ResponseController 解包使用。
func (w *ResponseWriter) Unwrap() http.ResponseWriter {
	return w.w
}

// HeaderWritten 报告响应头是否已经提交写出。
func (w *ResponseWriter) HeaderWritten() bool {
	return w.headerWritten
}

// StatusCode 返回已记录的最终 HTTP 状态码；若响应头尚未写出则返回 0。
func (w *ResponseWriter) StatusCode() int {
	return w.statusCode
}

// BytesWritten 返回已成功写出的响应体总字节数。
func (w *ResponseWriter) BytesWritten() int {
	return w.bytesWritten
}

func findResponseWriter(w http.ResponseWriter) *ResponseWriter {
	for w != nil {
		if rw, ok := w.(*ResponseWriter); ok {
			return rw
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = u.Unwrap()
	}
	return nil
}

func ensureResponseWriter(w http.ResponseWriter) (*ResponseWriter, http.ResponseWriter) {
	if rw := findResponseWriter(w); rw != nil {
		return rw, w
	}
	rw := WrapResponseWriter(w)
	if rw == nil {
		return nil, nil
	}
	return rw, rw
}
