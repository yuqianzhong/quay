package httpx

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/yuqianzhong/quay/errs"
)

const contentTypeJSON = "application/json; charset=utf-8"

// DefaultMaxBodyBytes 是 DecodeJSON 默认允许的最大请求体字节数（1MiB）。
const DefaultMaxBodyBytes int64 = 1 << 20

// ErrInvalidBody 是 DecodeJSON 在请求体非法或超出大小上限时使用的默认错误模板。
var ErrInvalidBody = errs.New(http.StatusBadRequest, errs.InvalidArgument, "invalid request body")

// DecodeOption 配置 DecodeJSON 的解码行为。
type DecodeOption func(*decodeConfig)

type decodeConfig struct {
	maxBodyBytes int64
}

// WithMaxBodyBytes 设置 DecodeJSON 允许读取的最大请求体字节数。
// 若 n <= 0，则保持默认上限 DefaultMaxBodyBytes。
func WithMaxBodyBytes(n int64) DecodeOption {
	return func(cfg *decodeConfig) {
		if n > 0 {
			cfg.maxBodyBytes = n
		}
	}
}

// WriteJSON 先将 v 序列化至内存缓冲区确认无误后，再写入响应头与 JSON 响应体。
// 成功响应不附加额外信封；状态码为 204 或 304 时仅写出状态码而不写入响应体。
func WriteJSON(w http.ResponseWriter, status int, v any) error {
	if status == http.StatusNoContent || status == http.StatusNotModified {
		w.WriteHeader(status)
		return nil
	}

	data, err := json.Marshal(v)
	if err != nil {
		return err
	}

	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_, err = w.Write(data)
	return err
}

// DecodeJSON 从请求体解码单个 JSON 值到 dst 中。
// 默认限制请求体大小为 DefaultMaxBodyBytes（1MiB），可通过 WithMaxBodyBytes 覆写。
// 空请求体、语法错误、重复键、类型不匹配、多余尾随数据与超限请求体均会被转换为
// InvalidArgument 业务错误；服务端参数错误（如非指针或 nil 的 dst）与上下文取消/超时错误原样透传。
func DecodeJSON(r *http.Request, dst any, opts ...DecodeOption) error {
	if r == nil || r.Body == nil {
		return ErrInvalidBody.WithMessage("request body must not be empty")
	}

	cfg := decodeConfig{
		maxBodyBytes: DefaultMaxBodyBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	limited := http.MaxBytesReader(nil, r.Body, cfg.maxBodyBytes)
	dec := jsontext.NewDecoder(limited)

	if err := json.UnmarshalDecode(dec, dst); err != nil {
		if isInvalidDecodeTarget(dst) {
			return err
		}
		return classifyDecodeError(err)
	}

	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		if err == nil {
			return ErrInvalidBody.WithMessage("request body must contain a single JSON value")
		}
		return classifyDecodeError(err)
	}
	return nil
}

func isInvalidDecodeTarget(dst any) bool {
	rv := reflect.ValueOf(dst)
	return !rv.IsValid() || rv.Kind() != reflect.Pointer || rv.IsNil()
}

func classifyDecodeError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if _, ok := errs.From(err); ok {
		return err
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return ErrInvalidBody.WithMessage("request body too large").Wrap(err)
	}
	if errors.Is(err, io.EOF) {
		return ErrInvalidBody.WithMessage("request body must not be empty").Wrap(err)
	}
	if semErr, ok := errors.AsType[*json.SemanticError](err); ok {
		if field := jsonFieldPath(semErr.JSONPointer); field != "" {
			return ErrInvalidBody.Wrapf(err, "invalid value for field %s", field)
		}
		return ErrInvalidBody.WithMessage("invalid JSON request body").Wrap(err)
	}
	return ErrInvalidBody.WithMessage("invalid JSON request body").Wrap(err)
}

func jsonFieldPath(ptr jsontext.Pointer) string {
	if ptr == "" {
		return ""
	}
	return strings.Join(slices.Collect(ptr.Tokens()), ".")
}
