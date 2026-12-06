package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// AccessLogOption 配置 AccessLog 中间件的行为选项。
type AccessLogOption func(*accessLogConfig)

type accessLogConfig struct {
	logger    *slog.Logger
	skipPaths map[string]struct{}
}

// WithAccessLogLogger 配置 AccessLog 记录访问日志使用的 *slog.Logger。
// 若 logger 为 nil，则在记录日志时动态回退至 slog.Default()。
func WithAccessLogLogger(logger *slog.Logger) AccessLogOption {
	return func(cfg *accessLogConfig) {
		if logger != nil {
			cfg.logger = logger
		}
	}
}

// WithAccessLogSkipPaths 配置需要跳过访问日志记录的精确请求路径列表（如 /healthz）。
func WithAccessLogSkipPaths(paths ...string) AccessLogOption {
	return func(cfg *accessLogConfig) {
		if len(paths) == 0 {
			return
		}
		if cfg.skipPaths == nil {
			cfg.skipPaths = make(map[string]struct{}, len(paths))
		}
		for _, p := range paths {
			if p != "" {
				cfg.skipPaths[p] = struct{}{}
			}
		}
	}
}

// AccessLog 返回脱敏访问日志中间件。
// 固定记录 method、path（不含 query string）、route（chi 路由模式）、status、bytes 与 duration_ms，
// 绝不记录请求体、Authorization 或 Cookie；内部通过 ResponseWriter 包装响应以保持 Unwrap 与流式接口兼容。
func AccessLog(opts ...AccessLogOption) func(http.Handler) http.Handler {
	var cfg accessLogConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	fixedLogger := cfg.logger
	skipPaths := cfg.skipPaths

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rw, w := ensureResponseWriter(w)

			rctx := chi.RouteContext(r.Context())
			if rctx == nil {
				if routes, ok := next.(chi.Routes); ok {
					rctx = chi.NewRouteContext()
					rctx.Routes = routes
					r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
				}
			}

			next.ServeHTTP(w, r)

			path := ""
			if r.URL != nil {
				path = r.URL.Path
			}
			if _, skip := skipPaths[path]; skip {
				return
			}

			status := rw.StatusCode()
			if status == 0 && r.Context().Err() == nil {
				status = http.StatusOK
			}

			route := ""
			if rctx != nil {
				route = rctx.RoutePattern()
			}
			if route == "" {
				route = r.Pattern
			}

			durationMs := float64(time.Since(start)) / float64(time.Millisecond)
			logger := fixedLogger
			if logger == nil {
				logger = slog.Default()
			}

			logger.LogAttrs(
				r.Context(),
				logLevelForStatus(status),
				"http access",
				slog.String("method", r.Method),
				slog.String("path", path),
				slog.String("route", route),
				slog.Int("status", status),
				slog.Int("bytes", rw.BytesWritten()),
				slog.Float64("duration_ms", durationMs),
			)
		})
	}
}
