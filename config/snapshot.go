package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"time"
)

type visitKey struct {
	kind   reflect.Kind
	ptr    uintptr
	typ    reflect.Type
	length int
}

// Snapshot 表示已执行敏感字段脱敏处理的不可变配置快照。
// 所有标注了 sensitive:"true" 的敏感字段均以 RedactedValue（"[REDACTED]"）呈现。
//
// Snapshot 实现了 slog.LogValuer、json.Marshaler 与 fmt.Stringer，并发读安全，
// 可直接作为结构化字段输出至启动日志。
type Snapshot struct {
	data map[string]any
}

// NewSnapshot 根据目标配置结构体构建脱敏配置快照。
// cfg 必须为结构体值或非空结构体指针；构建过程遵循 koanf 标签规则（支持 squash 与 "-" 忽略），
// 并将所有敏感字段替换为 RedactedValue。
func NewSnapshot(cfg any) (*Snapshot, error) {
	if cfg == nil {
		return nil, errors.New("config: snapshot source must be a struct or non-nil pointer to a struct")
	}
	v := reflect.ValueOf(cfg)
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil, fmt.Errorf("config: snapshot source must be a struct or non-nil pointer to a struct, got %T", cfg)
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil, fmt.Errorf("config: snapshot source must be a struct or non-nil pointer to a struct, got %T", cfg)
	}

	out := make(map[string]any)
	visited := make(map[visitKey]bool)
	snapshotStructIntoMap(v, out, visited)
	return &Snapshot{data: out}, nil
}

// Map 返回脱敏快照的深拷贝键值映射。
// 接收者为 nil 时返回 nil。
func (s *Snapshot) Map() map[string]any {
	if s == nil {
		return nil
	}
	return cloneMap(s.data)
}

// MarshalJSON 实现 json.Marshaler 接口，将脱敏快照编码为 JSON 对象。
func (s *Snapshot) MarshalJSON() ([]byte, error) {
	if s == nil {
		return []byte("null"), nil
	}
	return json.Marshal(s.data)
}

// LogValue 实现 slog.LogValuer 接口，将脱敏快照以嵌套分组形式输出到 slog 日志。
func (s *Snapshot) LogValue() slog.Value {
	if s == nil || len(s.data) == 0 {
		return slog.GroupValue()
	}
	return mapToLogValue(s.data)
}

// String 返回脱敏快照的 JSON 字符串表示。
func (s *Snapshot) String() string {
	if s == nil {
		return "{}"
	}
	b, err := json.Marshal(s.data)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func snapshotStructIntoMap(v reflect.Value, out map[string]any, visited map[visitKey]bool) {
	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		tagName, squash, ignored := parseKoanfTag(field)
		if ignored {
			continue
		}
		if !field.IsExported() && !squash {
			continue
		}

		fv := v.Field(i)
		ft := derefType(field.Type)
		sensitive := parseSensitiveTag(field)

		if squash && ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
			if sensitive {
				snapshotSensitiveSquashed(fv, out)
				continue
			}
			var trackedKeys []visitKey
			cyclic := false
			for fv.Kind() == reflect.Pointer {
				if fv.IsNil() {
					break
				}
				key := visitKey{kind: reflect.Pointer, ptr: fv.Pointer(), typ: fv.Type()}
				if visited[key] {
					cyclic = true
					break
				}
				visited[key] = true
				trackedKeys = append(trackedKeys, key)
				fv = fv.Elem()
			}
			if !cyclic && fv.Kind() == reflect.Struct {
				snapshotStructIntoMap(fv, out, visited)
			}
			for _, key := range trackedKeys {
				delete(visited, key)
			}
			continue
		}

		segment := tagName
		if segment == "" {
			segment = field.Name
		}

		if sensitive {
			out[segment] = RedactedValue
			continue
		}

		out[segment] = snapshotValue(fv, visited)
	}
}

func snapshotSensitiveSquashed(v reflect.Value, out map[string]any) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		tagName, squash, ignored := parseKoanfTag(field)
		if ignored {
			continue
		}
		if !field.IsExported() && !squash {
			continue
		}
		ft := derefType(field.Type)
		if squash && ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
			snapshotSensitiveSquashed(v.Field(i), out)
			continue
		}
		segment := tagName
		if segment == "" {
			segment = field.Name
		}
		out[segment] = RedactedValue
	}
}

func snapshotValue(v reflect.Value, visited map[visitKey]bool) any {
	if !v.IsValid() {
		return nil
	}

	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		if v.Kind() == reflect.Pointer {
			key := visitKey{kind: reflect.Pointer, ptr: v.Pointer(), typ: v.Type()}
			if visited[key] {
				return nil
			}
			visited[key] = true
			defer delete(visited, key)
		}
		v = v.Elem()
	}

	if v.CanInterface() {
		if v.Type() == durationType {
			return v.Interface().(time.Duration).String()
		}
		if implementsTextMarshaler(v) && !containsSensitiveField(v, visited) {
			if text, ok := marshalTextIfSupported(v); ok {
				return text
			}
		}
	}

	switch v.Kind() {
	case reflect.Struct:
		m := make(map[string]any)
		snapshotStructIntoMap(v, m, visited)
		return m

	case reflect.Slice:
		if v.IsNil() {
			return nil
		}
		if v.Len() > 0 {
			key := visitKey{kind: reflect.Slice, ptr: v.Pointer(), typ: v.Type(), length: v.Len()}
			if visited[key] {
				return nil
			}
			visited[key] = true
			defer delete(visited, key)
		}
		items := make([]any, v.Len())
		for i := range v.Len() {
			items[i] = snapshotValue(v.Index(i), visited)
		}
		return items

	case reflect.Array:
		items := make([]any, v.Len())
		for i := range v.Len() {
			items[i] = snapshotValue(v.Index(i), visited)
		}
		return items

	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		if v.Len() > 0 {
			key := visitKey{kind: reflect.Map, ptr: v.Pointer(), typ: v.Type()}
			if visited[key] {
				return nil
			}
			visited[key] = true
			defer delete(visited, key)
		}
		m := make(map[string]any, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := fmt.Sprint(iter.Key().Interface())
			m[key] = snapshotValue(iter.Value(), visited)
		}
		return m

	default:
		if v.CanInterface() {
			return v.Interface()
		}
		return nil
	}
}

func mapToLogValue(m map[string]any) slog.Value {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	attrs := make([]slog.Attr, 0, len(keys))
	for _, k := range keys {
		val := m[k]
		if nested, ok := val.(map[string]any); ok {
			attrs = append(attrs, slog.Attr{Key: k, Value: mapToLogValue(nested)})
			continue
		}
		attrs = append(attrs, slog.Any(k, val))
	}
	return slog.GroupValue(attrs...)
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneValue(v)
	}
	return dst
}

func cloneValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneMap(val)
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = cloneValue(item)
		}
		return out
	default:
		return v
	}
}

func implementsTextMarshaler(v reflect.Value) bool {
	if v.CanAddr() && v.Addr().CanInterface() && v.Addr().Type().Implements(textMarshalerType) {
		return true
	}
	if v.CanInterface() && (v.Type().Implements(textMarshalerType) || reflect.PointerTo(v.Type()).Implements(textMarshalerType)) {
		return true
	}
	return false
}

func containsSensitiveField(v reflect.Value, activeVisited map[visitKey]bool) bool {
	switch v.Kind() {
	case reflect.Struct, reflect.Slice, reflect.Array, reflect.Map:
		return hasSensitiveValue(v, activeVisited, make(map[visitKey]bool), make(map[reflect.Type]bool))
	default:
		return false
	}
}

func hasSensitiveValue(v reflect.Value, activeVisited map[visitKey]bool, seenValues map[visitKey]bool, seenTypes map[reflect.Type]bool) bool {
	if !v.IsValid() {
		return false
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			if v.Kind() == reflect.Pointer {
				return hasSensitiveStructType(v.Type(), seenTypes)
			}
			return false
		}
		if v.Kind() == reflect.Pointer {
			key := visitKey{kind: reflect.Pointer, ptr: v.Pointer(), typ: v.Type()}
			if activeVisited[key] || seenValues[key] {
				return false
			}
			seenValues[key] = true
		}
		v = v.Elem()
	}

	switch v.Kind() {
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			if parseSensitiveTag(field) {
				return true
			}
			if hasSensitiveValue(v.Field(i), activeVisited, seenValues, seenTypes) {
				return true
			}
		}
	case reflect.Slice:
		if v.IsNil() {
			return false
		}
		if v.Len() > 0 {
			key := visitKey{kind: reflect.Slice, ptr: v.Pointer(), typ: v.Type(), length: v.Len()}
			if activeVisited[key] || seenValues[key] {
				return false
			}
			seenValues[key] = true
		}
		for i := range v.Len() {
			if hasSensitiveValue(v.Index(i), activeVisited, seenValues, seenTypes) {
				return true
			}
		}
	case reflect.Array:
		for i := range v.Len() {
			if hasSensitiveValue(v.Index(i), activeVisited, seenValues, seenTypes) {
				return true
			}
		}
	case reflect.Map:
		if v.IsNil() {
			return false
		}
		if v.Len() > 0 {
			key := visitKey{kind: reflect.Map, ptr: v.Pointer(), typ: v.Type()}
			if activeVisited[key] || seenValues[key] {
				return false
			}
			seenValues[key] = true
		}
		iter := v.MapRange()
		for iter.Next() {
			if hasSensitiveValue(iter.Value(), activeVisited, seenValues, seenTypes) {
				return true
			}
		}
	}
	return false
}

func hasSensitiveStructType(t reflect.Type, seenTypes map[reflect.Type]bool) bool {
	t = derefType(t)
	if t.Kind() != reflect.Struct || seenTypes[t] {
		return false
	}
	seenTypes[t] = true
	for field := range t.Fields() {
		if parseSensitiveTag(field) {
			return true
		}
		ft := derefType(field.Type)
		switch ft.Kind() {
		case reflect.Struct:
			if hasSensitiveStructType(ft, seenTypes) {
				return true
			}
		case reflect.Slice, reflect.Array, reflect.Map:
			if hasSensitiveStructType(ft.Elem(), seenTypes) {
				return true
			}
		}
	}
	return false
}
