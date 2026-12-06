package httpx

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"

	"github.com/yuqianzhong/quay/log"
)

const maxRequestIDLength = 128

// RequestIDOption 配置 RequestID 中间件的行为选项。
type RequestIDOption func(*requestIDConfig)

type requestIDConfig struct {
	ignoreInbound bool
}

// WithIgnoreInboundRequestID 配置是否强制忽略入站 X-Request-ID 请求头并始终重新生成请求标识。
func WithIgnoreInboundRequestID(ignore bool) RequestIDOption {
	return func(cfg *requestIDConfig) {
		cfg.ignoreInbound = ignore
	}
}

// RequestID 返回请求标识中间件。
// 默认校验入站 X-Request-ID 非空、长度不超过 128 且仅包含 [A-Za-z0-9._-] 安全字符后透传；
// 缺失、非法或启用强制重生时使用 crypto/rand 生成 32 位小写十六进制标识，
// 并同步写入 X-Request-ID 响应头及请求上下文（log.WithRequestID）。
func RequestID(opts ...RequestIDOption) func(http.Handler) http.Handler {
	var cfg requestIDConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var id string
			if !cfg.ignoreInbound {
				id = sanitizeRequestID(r.Header.Get(HeaderRequestID))
			}
			if id == "" {
				id = generateRequestID()
			}
			w.Header().Set(HeaderRequestID, id)
			ctx := log.WithRequestID(r.Context(), id)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func sanitizeRequestID(raw string) string {
	if raw == "" || len(raw) > maxRequestIDLength {
		return ""
	}
	for i := range len(raw) {
		c := raw[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return ""
		}
	}
	return raw
}

func generateRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
