package httpx

import (
	"net/http"

	"github.com/yuqianzhong/quay/errs"
)

// DefaultStatusCode 返回错误类别 kind 对应的默认 HTTP 状态码。
// 对于未定义的错误类别，返回 500（http.StatusInternalServerError）。
func DefaultStatusCode(kind errs.Kind) int {
	switch kind {
	case errs.InvalidArgument:
		return http.StatusBadRequest
	case errs.Unauthenticated:
		return http.StatusUnauthorized
	case errs.PermissionDenied:
		return http.StatusForbidden
	case errs.NotFound:
		return http.StatusNotFound
	case errs.Conflict:
		return http.StatusConflict
	case errs.PreconditionFailed:
		return http.StatusPreconditionFailed
	case errs.TooManyRequests:
		return http.StatusTooManyRequests
	case errs.Internal:
		return http.StatusInternalServerError
	case errs.Unavailable:
		return http.StatusServiceUnavailable
	case errs.DeadlineExceeded:
		return http.StatusGatewayTimeout
	default:
		return http.StatusInternalServerError
	}
}
