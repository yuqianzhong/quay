package config

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/go-viper/mapstructure/v2"
)

// RedactedValue 为敏感字段在错误消息与配置快照中统一使用的脱敏占位文本。
const RedactedValue = "[REDACTED]"

// Layer 表示生效配置项所属的配置层。
type Layer string

const (
	// LayerDefault 表示调用方在目标结构体中预填的默认值配置层。
	LayerDefault Layer = "default"
	// LayerYAML 表示 YAML 配置文件对应的配置层。
	LayerYAML Layer = "yaml"
	// LayerEnv 表示环境变量对应的配置层。
	LayerEnv Layer = "env"
	// LayerOverride 表示通过 WithOverrides 传入的显式覆盖配置层。
	LayerOverride Layer = "override"
)

// Stage 表示配置加载与校验管线中发生错误的阶段。
type Stage string

const (
	// StageDecode 表示配置读取、未知键检查或类型解码阶段。
	StageDecode Stage = "decode"
	// StageTagValidate 表示基于结构体标签的校验阶段。
	StageTagValidate Stage = "tag_validate"
	// StageCustomValidate 表示递归执行自定义 Validate 方法的校验阶段。
	StageCustomValidate Stage = "custom_validate"
)

// Source 描述单个配置项生效值对应的配置层与来源键名。
type Source struct {
	Layer Layer
	Key   string
	File  string
}

// String 返回可读的配置来源描述，包含配置层、文件路径（如有）与来源键名。
func (s Source) String() string {
	switch s.Layer {
	case LayerYAML:
		if s.File != "" && s.Key != "" {
			return fmt.Sprintf("yaml %q key %q", s.File, s.Key)
		}
		if s.Key != "" {
			return fmt.Sprintf("yaml key %q", s.Key)
		}
		if s.File != "" {
			return fmt.Sprintf("yaml %q", s.File)
		}
		return string(LayerYAML)
	case LayerEnv:
		if s.Key != "" {
			return "env " + s.Key
		}
		return string(LayerEnv)
	case LayerOverride:
		if s.Key != "" {
			return fmt.Sprintf("override key %q", s.Key)
		}
		return string(LayerOverride)
	case LayerDefault:
		if s.Key != "" {
			return fmt.Sprintf("default key %q", s.Key)
		}
		return string(LayerDefault)
	default:
		if s.Key != "" {
			return s.Key
		}
		return string(LayerDefault)
	}
}

// FieldError 表示单个配置字段或配置子树的解码与校验错误，携带字段路径、配置来源与脱敏后的错误说明。
type FieldError struct {
	Stage     Stage
	Field     string
	Source    Source
	Sensitive bool
	Rule      string
	Message   string
	Err       error
}

// Error 实现 error 接口。
func (e *FieldError) Error() string {
	if e == nil {
		return "<nil>"
	}
	var b strings.Builder
	b.WriteString("config")
	if e.Stage != "" {
		b.WriteString(" [")
		b.WriteString(string(e.Stage))
		b.WriteByte(']')
	}
	if e.Field != "" {
		b.WriteString(" field ")
		fmt.Fprintf(&b, "%q", e.Field)
	}
	if src := e.Source.String(); src != "" {
		b.WriteString(" (source: ")
		b.WriteString(src)
		b.WriteByte(')')
	}
	b.WriteString(": ")
	if e.Message != "" {
		b.WriteString(e.Message)
	} else if e.Err != nil {
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

// Unwrap 返回经过脱敏处理后的底层错误，以便调用方配合 errors.Is 或 errors.As 使用。
func (e *FieldError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Error 汇总单次配置加载或校验阶段中产生的一个或多个 FieldError。
// 调用方可通过 errors.As 提取 *Error 或单个 *FieldError。
type Error struct {
	Stage  Stage
	Errors []*FieldError
}

// Error 实现 error 接口。
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if len(e.Errors) == 0 {
		if e.Stage != "" {
			return fmt.Sprintf("config [%s] error", e.Stage)
		}
		return "config error"
	}
	if len(e.Errors) == 1 {
		return e.Errors[0].Error()
	}
	parts := make([]string, len(e.Errors))
	for i, fe := range e.Errors {
		parts[i] = fe.Error()
	}
	return strings.Join(parts, "; ")
}

// Unwrap 返回包含的所有 FieldError 切片，以支持标准库 errors.Is 与 errors.As 遍历。
func (e *Error) Unwrap() []error {
	if e == nil || len(e.Errors) == 0 {
		return nil
	}
	out := make([]error, len(e.Errors))
	for i, fe := range e.Errors {
		out[i] = fe
	}
	return out
}

type sourceTracker struct {
	byKey map[string]Source
}

func newSourceTracker() *sourceTracker {
	return &sourceTracker{
		byKey: make(map[string]Source),
	}
}

func (t *sourceTracker) recordMap(layer Layer, filePath string, raw map[string]any, prefix string) {
	for k, v := range raw {
		keyPath := k
		if prefix != "" {
			keyPath = prefix + keyDelim + k
		}
		t.byKey[keyPath] = Source{
			Layer: layer,
			Key:   keyPath,
			File:  filePath,
		}
		if nested, ok := v.(map[string]any); ok {
			t.recordMap(layer, filePath, nested, keyPath)
		}
	}
}

func (t *sourceTracker) recordEnv(keyPath, envName string) {
	t.byKey[keyPath] = Source{
		Layer: LayerEnv,
		Key:   envName,
	}
}

func (t *sourceTracker) resolve(fieldPath string) Source {
	if fieldPath != "" {
		if src, ok := t.resolveExactOrHigherSubtree(fieldPath); ok {
			return src
		}
		if normalized := normalizeBracketFieldPath(fieldPath); normalized != fieldPath {
			if src, ok := t.resolveExactOrHigherSubtree(normalized); ok {
				return src
			}
		}
		if base := stripSliceIndex(fieldPath); base != "" {
			if src, ok := t.resolveExactOrHigherSubtree(base); ok {
				return src
			}
		}
	}
	if src, ok := t.resolveSubtree(fieldPath); ok {
		return src
	}
	return Source{
		Layer: LayerDefault,
		Key:   fieldPath,
	}
}

func (t *sourceTracker) resolveExactOrHigherSubtree(key string) (Source, bool) {
	src, ok := t.byKey[key]
	if !ok {
		return Source{}, false
	}
	if sub, subOK := t.resolveSubtree(key); subOK && layerRank(sub.Layer) > layerRank(src.Layer) {
		return sub, true
	}
	return src, true
}

func (t *sourceTracker) resolveSubtree(prefix string) (Source, bool) {
	var best Source
	bestRank := -1
	bestKey := ""

	keys := make([]string, 0, len(t.byKey))
	for k := range t.byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	dotPrefix := ""
	if prefix != "" {
		dotPrefix = prefix + keyDelim
	}

	for _, k := range keys {
		if prefix != "" && k != prefix && !strings.HasPrefix(k, dotPrefix) {
			continue
		}
		src := t.byKey[k]
		rank := layerRank(src.Layer)
		if rank > bestRank || (rank == bestRank && (bestKey == "" || k < bestKey)) {
			best = src
			bestRank = rank
			bestKey = k
		}
	}
	if bestRank < 0 {
		return Source{}, false
	}
	return best, true
}

func layerRank(l Layer) int {
	switch l {
	case LayerDefault:
		return 0
	case LayerYAML:
		return 1
	case LayerEnv:
		return 2
	case LayerOverride:
		return 3
	default:
		return 0
	}
}

func normalizeBracketFieldPath(path string) string {
	if !strings.Contains(path, "[") {
		return path
	}
	var b strings.Builder
	b.Grow(len(path))
	for i := 0; i < len(path); i++ {
		if path[i] == '[' {
			end := strings.IndexByte(path[i:], ']')
			if end > 1 {
				b.WriteByte('.')
				b.WriteString(path[i+1 : i+end])
				i += end
				continue
			}
		}
		b.WriteByte(path[i])
	}
	return b.String()
}

func stripSliceIndex(path string) string {
	idx := strings.IndexByte(path, '[')
	if idx <= 0 {
		return ""
	}
	return path[:idx]
}

func wrapDecodeError(err error, lctx *loadContext) error {
	leaves := flattenErrors(err)
	if len(leaves) == 0 {
		return nil
	}

	fieldErrs := make([]*FieldError, 0, len(leaves))
	for _, leaf := range leaves {
		rawFieldPath := ""
		msg := leaf.Error()
		cause := leaf
		if decErr, ok := errors.AsType[*mapstructure.DecodeError](leaf); ok {
			rawFieldPath = decErr.Name()
			if inner := decErr.Unwrap(); inner != nil {
				msg = inner.Error()
				cause = inner
			}
		} else {
			rawFieldPath = extractMapstructureField(msg)
		}

		fieldPath := lctx.schema.normalizeFieldPath(rawFieldPath)
		sensitive := lctx.schema.isSensitivePath(fieldPath)
		if sensitive {
			msg = formatRedactedDecodeMessage(leaf)
			cause = nil
		} else {
			msg = lctx.scrubber.scrubString(msg)
			cause = lctx.scrubber.scrubError(cause)
		}

		fieldErrs = append(fieldErrs, &FieldError{
			Stage:     StageDecode,
			Field:     fieldPath,
			Source:    lctx.sources.resolve(fieldPath),
			Sensitive: sensitive,
			Message:   msg,
			Err:       cause,
		})
	}
	return &Error{
		Stage:  StageDecode,
		Errors: fieldErrs,
	}
}

func formatRedactedDecodeMessage(leaf error) string {
	if unconv, ok := errors.AsType[*mapstructure.UnconvertibleTypeError](leaf); ok {
		return fmt.Sprintf("expected type %q, got unconvertible type %q, value: %s",
			unconv.Expected.Type(), fmt.Sprintf("%T", unconv.Value), RedactedValue)
	}
	if parseErr, ok := errors.AsType[*mapstructure.ParseError](leaf); ok {
		return fmt.Sprintf("cannot parse value %s as %q", RedactedValue, parseErr.Expected.Type())
	}
	return "invalid value " + RedactedValue
}

func flattenErrors(err error) []error {
	if err == nil {
		return nil
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		var out []error
		for _, sub := range multi.Unwrap() {
			out = append(out, flattenErrors(sub)...)
		}
		if len(out) > 0 {
			return out
		}
	}
	return []error{err}
}

func extractMapstructureField(msg string) string {
	if strings.HasPrefix(msg, "'") {
		if end := strings.IndexByte(msg[1:], '\''); end > 0 {
			return msg[1 : 1+end]
		}
	}
	const decodePrefix = "error decoding '"
	if _, rest, ok := strings.Cut(msg, decodePrefix); ok {
		if end := strings.IndexByte(rest, '\''); end > 0 {
			return rest[:end]
		}
	}
	return ""
}
