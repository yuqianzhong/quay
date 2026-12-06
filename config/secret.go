package config

import (
	"encoding/json"
	"log/slog"
)

// RedactedValue 是非空 [Secret] 的脱敏占位文本。
const RedactedValue = "[REDACTED]"

// Secret 保存敏感字段的原始文本。格式化、日志和序列化输出将非空值显示为 [RedactedValue]。
type Secret string

// Value 返回敏感字段的原始文本。
func (s Secret) Value() string {
	return string(s)
}

// String 返回脱敏后的文本。零值返回空字符串。
func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return RedactedValue
}

// GoString 返回用于 %#v 格式化的脱敏文本。
func (s Secret) GoString() string {
	return s.String()
}

// LogValue 返回脱敏后的日志属性值。
func (s Secret) LogValue() slog.Value {
	return slog.StringValue(s.String())
}

// MarshalJSON 将脱敏后的文本编码为 JSON 字符串。
func (s Secret) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

// MarshalText 返回脱敏后的文本。
func (s Secret) MarshalText() ([]byte, error) {
	return []byte(s.String()), nil
}

// UnmarshalText 用给定文本设置敏感字段的原始值。
func (s *Secret) UnmarshalText(text []byte) error {
	*s = Secret(text)
	return nil
}
