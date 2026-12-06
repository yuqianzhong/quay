package httpx

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/yuqianzhong/quay/log"
)

// TrustedProxyOption 配置 TrustedProxyIP 中间件的客户端 IP 解析行为。
type TrustedProxyOption func(*trustedProxyConfig)

type trustedProxyConfig struct {
	trustedProxies []netip.Prefix
	trustRealIP    bool
}

// WithTrustedProxies 配置允许解析转发头的可信代理网段列表。
// 未配置或列表为空时默认关闭转发头解析，仅取直连 RemoteAddr。
func WithTrustedProxies(prefixes ...netip.Prefix) TrustedProxyOption {
	return func(cfg *trustedProxyConfig) {
		for _, p := range prefixes {
			if p.IsValid() {
				cfg.trustedProxies = append(cfg.trustedProxies, p.Masked())
			}
		}
	}
}

// WithTrustRealIPHeader 配置在直连来源属于可信代理且缺失 X-Forwarded-For 时，
// 是否回退解析 X-Real-IP 请求头。默认关闭。
func WithTrustRealIPHeader(trust bool) TrustedProxyOption {
	return func(cfg *trustedProxyConfig) {
		cfg.trustRealIP = trust
	}
}

// TrustedProxyIP 返回客户端 IP 解析中间件，将解析结果通过 log.WithClientIP 写入请求上下文。
// 默认关闭转发头解析并直接提取 RemoteAddr 去掉端口；
// 仅在显式配置可信代理 CIDR 列表且直连来源命中该列表时，从右向左剥离 X-Forwarded-For，
// 并在开启 WithTrustRealIPHeader 时支持回退读取 X-Real-IP。
func TrustedProxyIP(opts ...TrustedProxyOption) func(http.Handler) http.Handler {
	var cfg trustedProxyConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	trusted := cfg.trustedProxies
	trustRealIP := cfg.trustRealIP

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := resolveClientIP(r, trusted, trustRealIP)
			ctx := log.WithClientIP(r.Context(), ip)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func resolveClientIP(r *http.Request, trusted []netip.Prefix, trustRealIP bool) string {
	remoteIP, fallback := extractRemoteAddr(r.RemoteAddr)
	if len(trusted) == 0 || !remoteIP.IsValid() || !isTrustedIP(remoteIP, trusted) {
		return fallback
	}

	hops := collectForwardedFor(r.Header.Values("X-Forwarded-For"))
	if len(hops) > 0 {
		lastValid := remoteIP
		for _, hop := range slices.Backward(hops) {
			addr, err := parseHeaderIP(hop)
			if err != nil {
				return lastValid.String()
			}
			lastValid = addr
			if !isTrustedIP(addr, trusted) {
				return addr.String()
			}
		}
		return lastValid.String()
	}

	if trustRealIP {
		if raw := strings.TrimSpace(r.Header.Get("X-Real-IP")); raw != "" {
			if addr, err := parseHeaderIP(raw); err == nil {
				return addr.String()
			}
		}
	}

	return remoteIP.String()
}

func extractRemoteAddr(remoteAddr string) (netip.Addr, string) {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	host = strings.TrimSpace(host)
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr, addr.String()
	}
	return netip.Addr{}, host
}

func collectForwardedFor(values []string) []string {
	var hops []string
	for _, value := range values {
		for part := range strings.SplitSeq(value, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				hops = append(hops, trimmed)
			}
		}
	}
	return hops
}

func parseHeaderIP(raw string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return netip.Addr{}, err
	}
	if addr.Zone() != "" {
		return netip.Addr{}, errors.New("httpx: zoned IP address not allowed in forwarded header")
	}
	return addr.Unmap(), nil
}

func isTrustedIP(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
