package config

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"
)

// Validator 表示配置结构体可选实现的自定义校验接口。
// Load 在结构体标签校验通过后，会按深度优先顺序递归执行根结构体与所有嵌套、嵌入结构体上的 Validate 方法。
type Validator interface {
	Validate() error
}

var validatorInterfaceType = reflect.TypeFor[Validator]()

func validateStructTags(dst any, rootType reflect.Type, lctx *loadContext) error {
	v := validator.New(validator.WithRequiredStructEnabled())
	err := v.Struct(dst)
	if err == nil {
		return nil
	}

	valErrs, ok := errors.AsType[validator.ValidationErrors](err)
	if !ok {
		return &Error{
			Stage: StageTagValidate,
			Errors: []*FieldError{
				{
					Stage:   StageTagValidate,
					Source:  lctx.sources.resolve(""),
					Message: lctx.scrubber.scrubString(err.Error()),
					Err:     lctx.scrubber.scrubError(err),
				},
			},
		}
	}

	fieldErrs := make([]*FieldError, 0, len(valErrs))
	for _, fe := range valErrs {
		fieldPath := resolveValidatorFieldPath(rootType, fe.StructNamespace())
		rule := formatValidationRule(fe.Tag(), fe.Param())
		sensitive := lctx.schema.isSensitivePath(fieldPath)
		msg := fmt.Sprintf("failed validation rule %q", rule)
		if sensitive {
			msg = fmt.Sprintf("failed validation rule %q (value %s)", rule, RedactedValue)
		}
		fieldErrs = append(fieldErrs, &FieldError{
			Stage:     StageTagValidate,
			Field:     fieldPath,
			Source:    lctx.sources.resolve(fieldPath),
			Sensitive: sensitive,
			Rule:      rule,
			Message:   msg,
		})
	}
	return &Error{
		Stage:  StageTagValidate,
		Errors: fieldErrs,
	}
}

func formatValidationRule(tag, param string) string {
	if param == "" {
		return tag
	}
	return tag + "=" + param
}

func resolveValidatorFieldPath(rootType reflect.Type, structNamespace string) string {
	curType := derefType(rootType)
	rest := structNamespace
	if name := curType.Name(); name != "" {
		if rest == name {
			return ""
		}
		if trimmed, ok := strings.CutPrefix(rest, name+keyDelim); ok {
			rest = trimmed
		}
	}
	if rest == "" {
		return ""
	}

	segments := splitNamespaceSegments(rest)
	parts := make([]string, 0, len(segments))

	for _, rawSeg := range segments {
		fieldName, indices := splitSegmentIndices(rawSeg)
		if curType == nil || curType.Kind() != reflect.Struct {
			parts = append(parts, rawSeg)
			curType = nil
			continue
		}

		chain, found := findStructFieldChain(curType, fieldName)
		if !found {
			parts = append(parts, rawSeg)
			curType = nil
			continue
		}

		for i, field := range chain {
			tagName, squash, _ := parseKoanfTag(field)
			ft := derefType(field.Type)
			isLast := i == len(chain)-1

			if squash && ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
				curType = ft
				continue
			}

			seg := tagName
			if seg == "" {
				seg = field.Name
			}

			parts = append(parts, seg)
			curType = ft

			if isLast {
				for _, indexVal := range indices {
					switch curType.Kind() {
					case reflect.Map:
						parts = append(parts, indexVal)
						curType = derefType(curType.Elem())
					case reflect.Slice, reflect.Array:
						appendBracketSegment(&parts, indexVal)
						curType = derefType(curType.Elem())
					default:
						appendBracketSegment(&parts, indexVal)
					}
				}
			}
		}
	}

	return strings.Join(parts, keyDelim)
}

func splitNamespaceSegments(ns string) []string {
	var segments []string
	start := 0
	depth := 0
	for i := range len(ns) {
		switch ns[i] {
		case '[':
			depth++
		case ']':
			if depth > 0 {
				depth--
			}
		case '.':
			if depth == 0 {
				segments = append(segments, ns[start:i])
				start = i + 1
			}
		}
	}
	if start <= len(ns) {
		segments = append(segments, ns[start:])
	}
	return segments
}

func splitSegmentIndices(seg string) (name string, indices []string) {
	open := strings.IndexByte(seg, '[')
	if open < 0 {
		return seg, nil
	}
	name = seg[:open]
	rest := seg[open:]
	for len(rest) > 0 {
		if rest[0] != '[' {
			return seg, nil
		}
		closeIdx := strings.IndexByte(rest, ']')
		if closeIdx < 0 {
			return seg, nil
		}
		indices = append(indices, rest[1:closeIdx])
		rest = rest[closeIdx+1:]
	}
	return name, indices
}

func findStructFieldChain(t reflect.Type, name string) ([]reflect.StructField, bool) {
	for f := range t.Fields() {
		if f.Name == name {
			return []reflect.StructField{f}, true
		}
	}
	for f := range t.Fields() {
		if !f.Anonymous {
			continue
		}
		ft := derefType(f.Type)
		if ft.Kind() != reflect.Struct {
			continue
		}
		if sub, ok := findStructFieldChain(ft, name); ok {
			chain := make([]reflect.StructField, 0, 1+len(sub))
			chain = append(chain, f)
			chain = append(chain, sub...)
			return chain, true
		}
	}
	return nil, false
}

func validateCustom(dst any, lctx *loadContext) error {
	var fieldErrs []*FieldError
	visited := make(map[visitKey]bool)
	walkCustomValidate(reflect.ValueOf(dst), "", lctx, visited, &fieldErrs)
	if len(fieldErrs) == 0 {
		return nil
	}
	return &Error{
		Stage:  StageCustomValidate,
		Errors: fieldErrs,
	}
}

func walkCustomValidate(v reflect.Value, path string, lctx *loadContext, visited map[visitKey]bool, out *[]*FieldError) {
	if !v.IsValid() {
		return
	}

	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		key := visitKey{kind: reflect.Pointer, ptr: v.Pointer(), typ: v.Type()}
		if visited[key] {
			return
		}
		visited[key] = true
		defer delete(visited, key)
		v = v.Elem()
	}

	switch v.Kind() {
	case reflect.Slice:
		if v.IsNil() {
			return
		}
		if v.Len() > 0 {
			key := visitKey{kind: reflect.Slice, ptr: v.Pointer(), typ: v.Type(), length: v.Len()}
			if visited[key] {
				return
			}
			visited[key] = true
			defer delete(visited, key)
		}
		for idx := range v.Len() {
			elemPath := path + "[" + strconv.Itoa(idx) + "]"
			walkCustomValidate(v.Index(idx), elemPath, lctx, visited, out)
		}
		return

	case reflect.Array:
		for idx := range v.Len() {
			elemPath := path + "[" + strconv.Itoa(idx) + "]"
			walkCustomValidate(v.Index(idx), elemPath, lctx, visited, out)
		}
		return

	case reflect.Map:
		if v.IsNil() {
			return
		}
		if v.Len() > 0 {
			key := visitKey{kind: reflect.Map, ptr: v.Pointer(), typ: v.Type()}
			if visited[key] {
				return
			}
			visited[key] = true
			defer delete(visited, key)
		}
		keys := v.MapKeys()
		sort.Slice(keys, func(a, b int) bool {
			return fmt.Sprint(keys[a].Interface()) < fmt.Sprint(keys[b].Interface())
		})
		for _, mk := range keys {
			kStr := fmt.Sprint(mk.Interface())
			elemPath := kStr
			if path != "" {
				elemPath = path + keyDelim + kStr
			}
			walkCustomValidate(v.MapIndex(mk), elemPath, lctx, visited, out)
		}
		return

	case reflect.Struct:
	default:
		return
	}

	if val, ok := resolveStructValidator(v); ok {
		if err := val.Validate(); err != nil {
			sensitive := lctx.schema.isSensitivePath(path)
			scrubbedErr := lctx.scrubber.scrubError(err)
			msg := lctx.scrubber.scrubString(err.Error())
			if sensitive && !strings.Contains(msg, RedactedValue) {
				msg = fmt.Sprintf("%s (%s)", msg, RedactedValue)
			}
			*out = append(*out, &FieldError{
				Stage:     StageCustomValidate,
				Field:     path,
				Source:    lctx.sources.resolve(path),
				Sensitive: sensitive,
				Message:   msg,
				Err:       scrubbedErr,
			})
		}
	}

	t := v.Type()
	if implementsTextUnmarshaler(t) {
		return
	}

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

		if squash && ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
			walkCustomValidate(fv, path, lctx, visited, out)
			continue
		}

		segment := tagName
		if segment == "" {
			segment = field.Name
		}
		childPath := segment
		if path != "" {
			childPath = path + keyDelim + segment
		}

		switch ft.Kind() {
		case reflect.Struct, reflect.Slice, reflect.Array, reflect.Map:
			walkCustomValidate(fv, childPath, lctx, visited, out)
		}
	}
}

func resolveStructValidator(v reflect.Value) (Validator, bool) {
	val, ok := asValidator(v)
	if !ok {
		return nil, false
	}
	if hasDirectValidateMethod(v.Type()) {
		return val, true
	}
	if shouldSkipPromotedValidator(v) {
		return nil, false
	}
	return val, true
}

func asValidator(v reflect.Value) (Validator, bool) {
	if v.CanAddr() && v.Addr().CanInterface() {
		if val, ok := reflect.TypeAssert[Validator](v.Addr()); ok {
			return val, true
		}
	}
	if v.CanInterface() {
		if val, ok := reflect.TypeAssert[Validator](v); ok {
			return val, true
		}
		if !v.CanAddr() && reflect.PointerTo(v.Type()).Implements(validatorInterfaceType) {
			cp := reflect.New(v.Type())
			cp.Elem().Set(v)
			if val, ok := reflect.TypeAssert[Validator](cp); ok {
				return val, true
			}
		}
	}
	return nil, false
}

func hasDirectValidateMethod(t reflect.Type) bool {
	if m, ok := t.MethodByName("Validate"); ok && isDirectMethod(m) {
		return true
	}
	if m, ok := reflect.PointerTo(t).MethodByName("Validate"); ok && isDirectMethod(m) {
		return true
	}
	return false
}

func isDirectMethod(m reflect.Method) bool {
	if !m.Func.IsValid() {
		return false
	}
	fn := runtime.FuncForPC(m.Func.Pointer())
	if fn == nil {
		return false
	}
	file, _ := fn.FileLine(fn.Entry())
	return file != "<autogenerated>"
}

func shouldSkipPromotedValidator(v reflect.Value) bool {
	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.Anonymous {
			continue
		}
		_, _, ignored := parseKoanfTag(field)
		ft := derefType(field.Type)
		if !typeImplementsValidator(ft) {
			continue
		}

		fv := v.Field(i)
		if ft.Kind() == reflect.Interface {
			for fv.Kind() == reflect.Pointer || fv.Kind() == reflect.Interface {
				if fv.IsNil() {
					return true
				}
				fv = fv.Elem()
			}
			if ignored {
				return true
			}
			if fv.Kind() == reflect.Struct && !hasDirectValidateMethod(fv.Type()) && shouldSkipPromotedValidator(fv) {
				return true
			}
			continue
		}
		for fv.Kind() == reflect.Pointer {
			if fv.IsNil() {
				return true
			}
			fv = fv.Elem()
		}
		if fv.Kind() != reflect.Struct {
			continue
		}
		if ignored {
			return true
		}
		if _, ok := asValidator(fv); ok {
			return true
		}
		if shouldSkipPromotedValidator(fv) {
			return true
		}
	}
	return false
}

func typeImplementsValidator(t reflect.Type) bool {
	return t.Implements(validatorInterfaceType) || reflect.PointerTo(t).Implements(validatorInterfaceType)
}
