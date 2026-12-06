package httpx

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/yuqianzhong/quay/log"
)

// RecovererOption 配置 Recoverer 中间件的行为选项。
type RecovererOption func(*recovererConfig)

type recovererConfig struct {
	errorHandler *ErrorHandler
	logger       *slog.Logger
}

// WithRecovererErrorHandler 配置 Recoverer 发生 panic 时使用的 ErrorHandler。
// 若 h 为 nil，则回退使用默认 ErrorHandler。
func WithRecovererErrorHandler(h *ErrorHandler) RecovererOption {
	return func(cfg *recovererConfig) {
		if h != nil {
			cfg.errorHandler = h
		}
	}
}

// WithRecovererLogger 配置 Recoverer 记录 panic 日志使用的 *slog.Logger。
// 若同时配置了自带 logger 的 ErrorHandler，则优先使用 ErrorHandler 的 logger；
// 若均未配置，则在记录日志时动态回退至 slog.Default()。
func WithRecovererLogger(logger *slog.Logger) RecovererOption {
	return func(cfg *recovererConfig) {
		if logger != nil {
			cfg.logger = logger
		}
	}
}

// Recoverer 返回 panic 恢复中间件。
// 未写出响应头时记录含堆栈的 Error 日志并通过统一错误响应返回安全错误 JSON（默认映射为 500）；
// 响应头已写出时记录含堆栈的 Error 日志并抛出 http.ErrAbortHandler 中断当前连接或流；
// 遇到 http.ErrAbortHandler 时按 net/http 约定直接重新 panic 放行。
func Recoverer(opts ...RecovererOption) func(http.Handler) http.Handler {
	var cfg recovererConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	eh := cfg.errorHandler.withFallbackLogger(cfg.logger)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rw, w := ensureResponseWriter(w)

			defer func() {
				rec := recover()
				if rec == nil {
					return
				}
				if isAbortHandlerPanic(rec) {
					panic(http.ErrAbortHandler)
				}

				ctx := requestContext(r)
				reqID := resolveRequestID(w, r)
				ctx = log.WithRequestID(ctx, reqID)
				bizErr := eh.resolveFallbackTemplate().WrapWithStack(fmt.Errorf("panic recovered: %v", rec))
				logger := eh.resolveLogger()

				if rw.HeaderWritten() {
					logger.LogAttrs(
						ctx,
						slog.LevelError,
						"http panic after response header written",
						requestLogAttrs(r, rw.StatusCode(), bizErr)...,
					)
					panic(http.ErrAbortHandler)
				}

				status := eh.StatusCode(bizErr.Kind())
				logger.LogAttrs(
					ctx,
					slog.LevelError,
					"http panic recovered",
					requestLogAttrs(r, status, bizErr)...,
				)
				writeErrorJSON(w, reqID, status, ErrorResponse{
					Code:    bizErr.Code(),
					Message: bizErr.Message(),
				})
			}()

			next.ServeHTTP(w, r)
		})
	}
}

func isAbortHandlerPanic(rec any) bool {
	err, ok := rec.(error)
	return ok && errors.Is(err, http.ErrAbortHandler)
}
