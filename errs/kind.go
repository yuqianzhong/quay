package errs

// Kind 表示归属于错误模板、与传输协议无关的错误类别。
// 传输层（如 httpx）根据 Kind 映射为对应的协议状态码。
type Kind uint8

const (
	// InvalidArgument 表示调用方提供了无效的输入参数。
	InvalidArgument Kind = iota + 1
	// Unauthenticated 表示请求缺少有效的身份认证凭据。
	Unauthenticated
	// PermissionDenied 表示已认证的调用方缺少执行该操作的权限。
	PermissionDenied
	// NotFound 表示请求的资源不存在。
	NotFound
	// Conflict 表示当前操作与资源当前状态冲突。
	Conflict
	// PreconditionFailed 表示未满足执行该操作所需的前置条件。
	PreconditionFailed
	// TooManyRequests 表示调用方已超出速率或配额限制。
	TooManyRequests
	// Internal 表示发生未预期的内部故障。
	Internal
	// Unavailable 表示服务或下游依赖暂时不可用。
	Unavailable
	// DeadlineExceeded 表示操作在完成前已超时。
	DeadlineExceeded
)

// Valid 报告 k 是否为 10 个内置错误类别之一。
func (k Kind) Valid() bool {
	return k >= InvalidArgument && k <= DeadlineExceeded
}

// String 返回错误类别稳定的 snake_case 名称；对于未定义的值返回 "unknown"。
func (k Kind) String() string {
	switch k {
	case InvalidArgument:
		return "invalid_argument"
	case Unauthenticated:
		return "unauthenticated"
	case PermissionDenied:
		return "permission_denied"
	case NotFound:
		return "not_found"
	case Conflict:
		return "conflict"
	case PreconditionFailed:
		return "precondition_failed"
	case TooManyRequests:
		return "too_many_requests"
	case Internal:
		return "internal"
	case Unavailable:
		return "unavailable"
	case DeadlineExceeded:
		return "deadline_exceeded"
	default:
		return "unknown"
	}
}
