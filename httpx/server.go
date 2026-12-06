package httpx

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// ServerOption 配置 Server 与默认中间件链的运行依赖。
type ServerOption func(*serverConfig)

type serverConfig struct {
	logger       *slog.Logger
	errorHandler *ErrorHandler
}

// WithServerLogger 配置 Server 访问日志、Recoverer 与底层 http.Server 错误日志使用的 *slog.Logger。
// 若 logger 为 nil，则回退至 slog.Default()。
func WithServerLogger(logger *slog.Logger) ServerOption {
	return func(cfg *serverConfig) {
		if logger != nil {
			cfg.logger = logger
		}
	}
}

// WithServerErrorHandler 配置 Server 内置 Recoverer 使用的 ErrorHandler。
// 若 h 为 nil，则根据 Server 的 logger 使用默认错误处理配置。
func WithServerErrorHandler(h *ErrorHandler) ServerOption {
	return func(cfg *serverConfig) {
		if h != nil {
			cfg.errorHandler = h
		}
	}
}

// HealthzHandler 返回轻量 /healthz 存活探针处理器。
// 仅允许 GET 与 HEAD 方法并返回 200 OK；其他请求方法返回 405 Method Not Allowed。
func HealthzHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("ok"))
		}
	}
}

// DefaultMiddlewares 根据 opts 返回按固定顺序组装的标准 HTTP 中间件链：
// RequestID → TrustedProxyIP → AccessLog → Recoverer。
// 当 opts 为 nil 时使用 NewServerOptions 默认值；配置非法时返回错误。
func DefaultMiddlewares(opts *ServerOptions, serverOpts ...ServerOption) ([]func(http.Handler) http.Handler, error) {
	return defaultMiddlewares(resolveServerOptions(opts), applyServerOptions(serverOpts))
}

func resolveServerOptions(opts *ServerOptions) *ServerOptions {
	if opts == nil {
		return NewServerOptions()
	}
	return opts
}

func applyServerOptions(serverOpts []ServerOption) serverConfig {
	var cfg serverConfig
	for _, opt := range serverOpts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

func defaultMiddlewares(opts *ServerOptions, cfg serverConfig) ([]func(http.Handler) http.Handler, error) {
	prefixes, err := opts.validateWithProxies()
	if err != nil {
		return nil, err
	}

	accessLogOpts := make([]AccessLogOption, 0, 2)
	if cfg.logger != nil {
		accessLogOpts = append(accessLogOpts, WithAccessLogLogger(cfg.logger))
	}
	if !opts.EnableHealthzLog {
		accessLogOpts = append(accessLogOpts, WithAccessLogSkipPaths(HealthzPath))
	}

	recovererOpts := make([]RecovererOption, 0, 2)
	if cfg.errorHandler != nil {
		recovererOpts = append(recovererOpts, WithRecovererErrorHandler(cfg.errorHandler))
	}
	if cfg.logger != nil {
		recovererOpts = append(recovererOpts, WithRecovererLogger(cfg.logger))
	}

	return []func(http.Handler) http.Handler{
		RequestID(WithIgnoreInboundRequestID(opts.IgnoreRequestID)),
		TrustedProxyIP(
			WithTrustedProxies(prefixes...),
			WithTrustRealIPHeader(opts.TrustRealIPHeader),
		),
		AccessLog(accessLogOpts...),
		Recoverer(recovererOpts...),
	}, nil
}

// Server 封装带生产安全超时默认值、标准中间件链、/healthz 探针与优雅关停能力的 HTTP 服务端运行时。
// 生命周期完全由外部传入的 context.Context 驱动，不在库内隐式注册操作系统信号监听。
type Server struct {
	httpServer      *http.Server
	shutdownTimeout time.Duration

	mu   sync.RWMutex
	addr string
}

// NewServer 根据服务端配置 opts、业务路由 handler 与可选运行参数创建 Server 实例。
// 当 opts 为 nil 时使用 NewServerOptions 默认值；当 handler 为 nil 或 opts 校验失败时返回错误。
func NewServer(opts *ServerOptions, handler http.Handler, serverOpts ...ServerOption) (*Server, error) {
	if handler == nil {
		return nil, errors.New("httpx: nil handler")
	}

	resolved := resolveServerOptions(opts)
	cfg := applyServerOptions(serverOpts)

	mws, err := defaultMiddlewares(resolved, cfg)
	if err != nil {
		return nil, err
	}

	wrapped := chainMiddlewares(mws, mountHealthz(handler))
	if routes, ok := handler.(chi.Routes); ok {
		wrapped = withChiRouteContext(routes, wrapped)
	}

	httpSrv := &http.Server{
		Addr:              resolved.Addr,
		Handler:           wrapped,
		ReadHeaderTimeout: resolved.ReadHeaderTimeout,
		ReadTimeout:       resolved.ReadTimeout,
		WriteTimeout:      resolved.WriteTimeout,
		IdleTimeout:       resolved.IdleTimeout,
		MaxHeaderBytes:    resolved.MaxHeaderBytes,
	}
	if cfg.logger != nil {
		httpSrv.ErrorLog = slog.NewLogLogger(cfg.logger.Handler(), slog.LevelError)
	}

	return &Server{
		httpServer:      httpSrv,
		shutdownTimeout: resolved.ShutdownTimeout,
		addr:            resolved.Addr,
	}, nil
}

// Handler 返回已装配默认中间件链与内置 /healthz 路由的完整 http.Handler。
func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

// Addr 返回服务端当前绑定的监听地址；在开始监听前返回配置的 Addr。
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.addr
}

// Run 在配置的地址上监听 TCP 连接并启动服务，直至外部 ctx 取消后按 ShutdownTimeout 执行优雅关停。
// 不会在库内部注册任何全局操作系统信号监听。
func (s *Server) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return nil
	default:
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", s.Addr())
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Serve 在调用方提供的 net.Listener 上启动服务，并在 ctx 取消时按 ShutdownTimeout 执行优雅关停。
// 若优雅关停超时则返回关停错误并强制关闭底层连接。
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		return errors.New("httpx: nil listener")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.setAddr(ln.Addr().String())
	if ctx.Err() != nil {
		_ = ln.Close()
		return nil
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.httpServer.Serve(ln)
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
		defer cancel()

		shutdownErr := s.httpServer.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			_ = s.httpServer.Close()
		}
		serveErr := <-errCh
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return errors.Join(shutdownErr, serveErr)
		}
		return shutdownErr
	}
}

func (s *Server) setAddr(addr string) {
	s.mu.Lock()
	s.addr = addr
	s.mu.Unlock()
}

func withChiRouteContext(routes chi.Routes, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if chi.RouteContext(r.Context()) == nil {
			rctx := chi.NewRouteContext()
			rctx.Routes = routes
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		}
		next.ServeHTTP(w, r)
	})
}

func mountHealthz(next http.Handler) http.Handler {
	healthz := HealthzHandler()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL != nil && r.URL.Path == HealthzPath {
			r.Pattern = HealthzPath
			if rctx := chi.RouteContext(r.Context()); rctx != nil {
				rctx.RoutePatterns = append(rctx.RoutePatterns, HealthzPath)
			}
			healthz.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func chainMiddlewares(mws []func(http.Handler) http.Handler, final http.Handler) http.Handler {
	h := final
	for _, mw := range slices.Backward(mws) {
		h = mw(h)
	}
	return h
}
