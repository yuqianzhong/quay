package config

import (
	"encoding/json/v2"
	"log/slog"
)

// RedactedValue 是非空 [Secret] 的脱敏占位文本。
const RedactedValue = "[REDACTED]"

// Secret 保存敏感文本，其格式化、日志和序列化接口将非空值显示为 [RedactedValue]。
// 在配置结构体中，Secret 值字段及其各级父字段应当导出。映射应使用普通的非敏感键，将 Secret 放在值中。
// 含有私有敏感状态的类型应自行实现日志和格式化接口，只输出可公开的字段。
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
