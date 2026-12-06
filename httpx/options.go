package httpx

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"time"
)

const (
	// DefaultAddr 是 ServerOptions 的默认监听地址。
	DefaultAddr = ":8080"

	// DefaultReadHeaderTimeout 是 ServerOptions 的默认请求头读取超时时间。
	DefaultReadHeaderTimeout = 5 * time.Second

	// DefaultReadTimeout 是 ServerOptions 的默认完整请求读取超时时间。
	DefaultReadTimeout = 15 * time.Second

	// DefaultWriteTimeout 是 ServerOptions 的默认响应写出超时时间。
	DefaultWriteTimeout = 30 * time.Second

	// DefaultIdleTimeout 是 ServerOptions 的默认空闲连接保活超时时间。
	DefaultIdleTimeout = 60 * time.Second

	// DefaultShutdownTimeout 是 ServerOptions 的默认优雅关停超时时间。
	DefaultShutdownTimeout = 15 * time.Second

	// DefaultMaxHeaderBytes 是 ServerOptions 的默认最大请求头字节数（1MiB）。
	DefaultMaxHeaderBytes = 1 << 20

	// HealthzPath 是内置轻量存活探针的固定请求路径。
	HealthzPath = "/healthz"
)

// ServerOptions 定义 HTTP 服务端运行时与默认中间件链的配置项。
// 同时携带 json、koanf 与 validate 结构体标签，可直接嵌入应用配置结构体并由 config.Load 加载校验。
type ServerOptions struct {
	Addr              string        `json:"addr"                 koanf:"addr"                 validate:"required"`
	ReadHeaderTimeout time.Duration `json:"read-header-timeout"  koanf:"read-header-timeout"  validate:"gt=0"`
	ReadTimeout       time.Duration `json:"read-timeout"         koanf:"read-timeout"         validate:"gte=0"`
	WriteTimeout      time.Duration `json:"write-timeout"        koanf:"write-timeout"        validate:"gte=0"`
	IdleTimeout       time.Duration `json:"idle-timeout"         koanf:"idle-timeout"         validate:"gte=0"`
	ShutdownTimeout   time.Duration `json:"shutdown-timeout"     koanf:"shutdown-timeout"     validate:"gt=0"`
	MaxHeaderBytes    int           `json:"max-header-bytes"     koanf:"max-header-bytes"     validate:"gt=0"`
	TrustedProxies    []string      `json:"trusted-proxies"      koanf:"trusted-proxies"      validate:"dive,cidr"`
	TrustRealIPHeader bool          `json:"trust-real-ip-header" koanf:"trust-real-ip-header"`
	IgnoreRequestID   bool          `json:"ignore-request-id"    koanf:"ignore-request-id"`
	EnableHealthzLog  bool          `json:"enable-healthz-log"   koanf:"enable-healthz-log"`
}

// NewServerOptions 返回带有生产安全默认值的 ServerOptions。
func NewServerOptions() *ServerOptions {
	return &ServerOptions{
		Addr:              DefaultAddr,
		ReadHeaderTimeout: DefaultReadHeaderTimeout,
		ReadTimeout:       DefaultReadTimeout,
		WriteTimeout:      DefaultWriteTimeout,
		IdleTimeout:       DefaultIdleTimeout,
		ShutdownTimeout:   DefaultShutdownTimeout,
		MaxHeaderBytes:    DefaultMaxHeaderBytes,
	}
}

// Validate 校验监听地址、超时参数、请求头上限以及可信代理 CIDR 列表的合法性。
func (o *ServerOptions) Validate() error {
	_, err := o.validateWithProxies()
	return err
}

func (o *ServerOptions) validateWithProxies() ([]netip.Prefix, error) {
	if o == nil {
		return nil, errors.New("httpx: nil server options")
	}

	var errs []error
	if err := validateListenAddr(o.Addr); err != nil {
		errs = append(errs, err)
	}
	if o.ReadHeaderTimeout <= 0 {
		errs = append(errs, fmt.Errorf("httpx: read-header-timeout must be positive, got %v", o.ReadHeaderTimeout))
	}
	if o.ReadTimeout < 0 {
		errs = append(errs, fmt.Errorf("httpx: read-timeout must not be negative, got %v", o.ReadTimeout))
	}
	if o.WriteTimeout < 0 {
		errs = append(errs, fmt.Errorf("httpx: write-timeout must not be negative, got %v", o.WriteTimeout))
	}
	if o.IdleTimeout < 0 {
		errs = append(errs, fmt.Errorf("httpx: idle-timeout must not be negative, got %v", o.IdleTimeout))
	}
	if o.ShutdownTimeout <= 0 {
		errs = append(errs, fmt.Errorf("httpx: shutdown-timeout must be positive, got %v", o.ShutdownTimeout))
	}
	if o.MaxHeaderBytes <= 0 {
		errs = append(errs, fmt.Errorf("httpx: max-header-bytes must be positive, got %d", o.MaxHeaderBytes))
	}
	prefixes, err := ParseTrustedProxies(o.TrustedProxies)
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return prefixes, nil
}

// ParseTrustedProxies 将 CIDR 字符串列表解析并规范化为可信代理网段前缀切片。
// 任意条目不是合法 IPv4 或 IPv6 CIDR 时返回错误。
func ParseTrustedProxies(cidrs []string) ([]netip.Prefix, error) {
	if len(cidrs) == 0 {
		return nil, nil
	}
	prefixes := make([]netip.Prefix, 0, len(cidrs))
	for i, raw := range cidrs {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return nil, fmt.Errorf("httpx: invalid trusted proxy CIDR at index %d (%q): %w", i, raw, err)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func validateListenAddr(addr string) error {
	if addr == "" {
		return errors.New("httpx: addr must not be empty")
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("httpx: invalid addr %q: %w", addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return fmt.Errorf("httpx: invalid port in addr %q", addr)
	}
	return nil
}
