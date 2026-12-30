package httpx

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/yuqianzhong/quay/errs"
	"github.com/yuqianzhong/quay/log"
)

// HeaderRequestID 是错误响应与链路关联使用的标准请求标识响应头名。
const HeaderRequestID = "X-Request-ID"

// ErrInternal 是未知错误兜底响应使用的默认 500 错误模板。
var ErrInternal = errs.New("common.internal_error", errs.Internal, "internal server error")

// ErrDeadlineExceeded 是未包装的 context.DeadlineExceeded 映射使用的默认 504 错误模板。
var ErrDeadlineExceeded = errs.New("common.deadline_exceeded", errs.DeadlineExceeded, "request timeout")

// ErrorResponse 包含业务错误码、可公开消息和可选的客户端插值参数。
type ErrorResponse struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params,omitempty"`
}

// HandlerFunc 是返回 error 的可选 HTTP 处理器函数类型，可通过 Handle 适配为标准 http.HandlerFunc。
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// ErrorOption 配置 ErrorHandler 的行为选项。
type ErrorOption func(*errorConfig)

type errorConfig struct {
	statusOverrides  map[errs.Kind]int
	fallbackTemplate *errs.Template
	logger           *slog.Logger
}

// WithStatusCode 覆写指定错误类别 kind 对应的 HTTP 状态码。
// 若 kind 未定义或 status 不在 100 至 599 范围内，则忽略该选项。
func WithStatusCode(kind errs.Kind, status int) ErrorOption {
	return func(cfg *errorConfig) {
		if !kind.Valid() || status < 100 || status > 599 {
			return
		}
		if cfg.statusOverrides == nil {
			cfg.statusOverrides = make(map[errs.Kind]int)
		}
		cfg.statusOverrides[kind] = status
	}
}

// WithFallbackTemplate 配置未知错误兜底使用的错误模板。
// 若 tmpl 为 nil，则保持默认 500 错误模板 ErrInternal。
func WithFallbackTemplate(tmpl *errs.Template) ErrorOption {
	return func(cfg *errorConfig) {
		if tmpl != nil {
			cfg.fallbackTemplate = tmpl
		}
	}
}

// WithLogger 配置 ErrorHandler 记录服务端错误诊断日志使用的 *slog.Logger。
// 若 logger 为 nil，则在写出错误时动态回退至 slog.Default()。
func WithLogger(logger *slog.Logger) ErrorOption {
	return func(cfg *errorConfig) {
		if logger != nil {
			cfg.logger = logger
		}
	}
}

// ErrorHandler 负责将错误映射为统一的 HTTP JSON 错误响应与分级服务端日志。
// 实例在构造后不可变，可并发安全地复用于多个请求与路由。
type ErrorHandler struct {
	statusOverrides  map[errs.Kind]int
	fallbackTemplate *errs.Template
	logger           *slog.Logger
}

var defaultErrorHandler = NewErrorHandler()

// NewErrorHandler 根据给定选项创建 ErrorHandler 实例。
func NewErrorHandler(opts ...ErrorOption) *ErrorHandler {
	cfg := errorConfig{
		fallbackTemplate: ErrInternal,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &ErrorHandler{
		statusOverrides:  cfg.statusOverrides,
		fallbackTemplate: cfg.fallbackTemplate,
		logger:           cfg.logger,
	}
}

// Handle 使用默认 ErrorHandler 将返回 error 的处理器适配为标准 http.HandlerFunc，
// 可直接挂载至原生 chi.Router 或任意标准 net/http 路由。
func Handle(fn HandlerFunc) http.HandlerFunc {
	return defaultErrorHandler.Handle(fn)
}

// WriteError 使用默认 ErrorHandler 将 err 写出为统一的错误响应并记录分级服务端日志。
// 响应头已写出状态的检测依赖 [ResponseWriter] 包装，详见 [ErrorHandler.WriteError]。
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	defaultErrorHandler.WriteError(w, r, err)
}

// StatusCode 返回错误类别 kind 在当前处理器下生效的 HTTP 状态码。
// 接收者为 nil 或未配置覆写时回退至 DefaultStatusCode。
func (h *ErrorHandler) StatusCode(kind errs.Kind) int {
	if h != nil && len(h.statusOverrides) > 0 {
		if status, ok := h.statusOverrides[kind]; ok {
			return status
		}
	}
	return DefaultStatusCode(kind)
}

// Handle 将返回 error 的 HandlerFunc 适配为标准 http.HandlerFunc。
// 当 fn 返回非 nil 错误时自动交由当前 ErrorHandler 的 WriteError 处理。
// 若 fn 为 nil 会立即 panic。
func (h *ErrorHandler) Handle(fn HandlerFunc) http.HandlerFunc {
	if fn == nil {
		panic("httpx: nil handler")
	}
	return func(w http.ResponseWriter, r *http.Request) {
		_, w = ensureResponseWriter(w)
		if err := fn(w, r); err != nil {
			h.WriteError(w, r, err)
		}
	}
}

// WriteError 将 err 映射为统一的 JSON 错误响应 [ErrorResponse] 并写入 X-Request-ID 响应头，
// 同时按状态码分级记录服务端诊断日志。插值参数无法编码为 JSON 时省略 params。
// 若 err 为 nil 则不执行任何操作；遇到 http.ErrAbortHandler 直接重新 panic 放行；
// 当 w 经由 [WrapResponseWriter]（或 [NewServer]、[DefaultMiddlewares]、[AccessLog]、
// [Recoverer]、[Handle] 自动注入的 [ResponseWriter]）从首次写入前开始跟踪且响应头已写出时，
// 仅记录含堆栈的 Error 日志而不覆写响应；在未接入上述链路的原生 http.Handler 中若需此保护，
// 调用方须在首次写出前使用 [WrapResponseWriter] 包装 w。
// 未包装为业务错误的 context.Canceled 不记 Error 日志，未包装的 context.DeadlineExceeded 默认映射为 504。
func (h *ErrorHandler) WriteError(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, http.ErrAbortHandler) {
		panic(http.ErrAbortHandler)
	}

	ctx := requestContext(r)
	reqID := resolveRequestID(w, r)
	ctx = log.WithRequestID(ctx, reqID)
	logger := h.resolveLogger()

	bizErr, isBizErr := errs.From(err)
	isCanceled := !isBizErr && errors.Is(err, context.Canceled)

	if rw := findResponseWriter(w); rw != nil && rw.HeaderWritten() {
		h.logAfterHeaderWritten(ctx, logger, r, rw.StatusCode(), err, bizErr, isBizErr, isCanceled)
		return
	}

	if isCanceled {
		if r != nil && errors.Is(r.Context().Err(), context.Canceled) {
			logger.LogAttrs(ctx, slog.LevelDebug, "http request canceled", requestLogAttrs(r, 0, err)...)
			return
		}
		bizErr = h.resolveFallbackTemplate().WrapWithStack(err)
		status := h.StatusCode(bizErr.Kind())
		logger.LogAttrs(ctx, slog.LevelDebug, "http request canceled", requestLogAttrs(r, status, bizErr)...)
		writeErrorJSON(w, reqID, status, bizErr)
		return
	}

	var status int
	switch {
	case isBizErr:
		status = h.StatusCode(bizErr.Kind())
	case errors.Is(err, context.DeadlineExceeded):
		bizErr = ErrDeadlineExceeded.Wrap(err)
		status = h.StatusCode(errs.DeadlineExceeded)
	default:
		bizErr = h.resolveFallbackTemplate().WrapWithStack(err)
		status = h.StatusCode(bizErr.Kind())
	}

	logger.LogAttrs(ctx, logLevelForStatus(status), "http request error", requestLogAttrs(r, status, bizErr)...)
	writeErrorJSON(w, reqID, status, bizErr)
}

func (h *ErrorHandler) logAfterHeaderWritten(
	ctx context.Context,
	logger *slog.Logger,
	r *http.Request,
	status int,
	rawErr error,
	bizErr *errs.Error,
	isBizErr bool,
	isCanceled bool,
) {
	if isCanceled {
		logger.LogAttrs(ctx, slog.LevelDebug, "http request canceled after response header written", requestLogAttrs(r, status, rawErr)...)
		return
	}
	if isBizErr {
		if bizErr.Stack() == "" {
			bizErr = bizErr.WithStack()
		}
	} else {
		bizErr = h.resolveFallbackTemplate().WrapWithStack(rawErr)
	}
	logger.LogAttrs(ctx, slog.LevelError, "http error after response header written", requestLogAttrs(r, status, bizErr)...)
}

func writeErrorJSON(w http.ResponseWriter, reqID string, status int, bizErr *errs.Error) {
	if w == nil {
		return
	}
	w.Header().Del("Content-Length")
	w.Header().Set(HeaderRequestID, reqID)
	body := ErrorResponse{
		Code:    bizErr.Code(),
		Message: bizErr.Message(),
		Params:  bizErr.Params(),
	}
	rw := WrapResponseWriter(w)
	if err := WriteJSON(rw, status, body); err != nil && !rw.HeaderWritten() && len(body.Params) > 0 {
		body.Params = nil
		_ = WriteJSON(rw, status, body)
	}
}

func (h *ErrorHandler) withFallbackLogger(logger *slog.Logger) *ErrorHandler {
	if h == nil {
		if logger != nil {
			return NewErrorHandler(WithLogger(logger))
		}
		return defaultErrorHandler
	}
	if logger == nil || h.logger != nil {
		return h
	}
	derived := *h
	derived.logger = logger
	return &derived
}

func (h *ErrorHandler) resolveLogger() *slog.Logger {
	if h != nil && h.logger != nil {
		return h.logger
	}
	return slog.Default()
}

func (h *ErrorHandler) resolveFallbackTemplate() *errs.Template {
	if h != nil && h.fallbackTemplate != nil {
		return h.fallbackTemplate
	}
	return ErrInternal
}

func logLevelForStatus(status int) slog.Level {
	if status >= http.StatusInternalServerError {
		return slog.LevelError
	}
	if status >= http.StatusBadRequest {
		return slog.LevelWarn
	}
	return slog.LevelInfo
}

func requestContext(r *http.Request) context.Context {
	if r != nil && r.Context() != nil {
		return r.Context()
	}
	return context.Background()
}

func requestLogAttrs(r *http.Request, status int, err any) []slog.Attr {
	attrs := make([]slog.Attr, 0, 4)
	if status > 0 {
		attrs = append(attrs, slog.Int("status", status))
	}
	if r != nil {
		if r.Method != "" {
			attrs = append(attrs, slog.String("method", r.Method))
		}
		if r.URL != nil && r.URL.Path != "" {
			attrs = append(attrs, slog.String("path", r.URL.Path))
		}
	}
	attrs = append(attrs, slog.Any("err", err))
	return attrs
}

func resolveRequestID(w http.ResponseWriter, r *http.Request) string {
	if r != nil {
		if id := log.RequestIDFromContext(r.Context()); id != "" {
			return id
		}
	}
	if w != nil {
		if id := sanitizeRequestID(w.Header().Get(HeaderRequestID)); id != "" {
			return id
		}
	}
	if r != nil {
		if id := sanitizeRequestID(r.Header.Get(HeaderRequestID)); id != "" {
			return id
		}
	}
	return generateRequestID()
}
