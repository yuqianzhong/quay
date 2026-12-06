package config

import (
	"encoding"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
)

var textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()

type nodeKind uint8

const (
	nodeStruct nodeKind = iota
	nodeLeaf
	nodeMap
	nodeSlice
)

type schemaNode struct {
	kind      nodeKind
	sensitive bool
	children  map[string]*schemaNode
	elemNode  *schemaNode
}

type fieldSpec struct {
	keyPath   string
	envName   string
	fieldType reflect.Type
	sensitive bool
}

type structSchema struct {
	root      *schemaNode
	envPrefix string
	envFields []fieldSpec
	envByName map[string]fieldSpec
}

func buildSchema(structType reflect.Type, rawEnvPrefix string) (*structSchema, error) {
	normPrefix := normalizeEnvPrefix(rawEnvPrefix)
	if rawEnvPrefix != "" && normPrefix == "" {
		return nil, fmt.Errorf("config: invalid env prefix %q: must contain at least one alphanumeric character", rawEnvPrefix)
	}
	s := &structSchema{
		root: &schemaNode{
			kind:     nodeStruct,
			children: make(map[string]*schemaNode),
		},
		envPrefix: normPrefix,
		envByName: make(map[string]fieldSpec),
	}

	visiting := make(map[reflect.Type]bool)
	if err := s.walkStruct(structType, "", s.root, true, false, visiting); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *structSchema) walkStruct(t reflect.Type, keyPrefix string, node *schemaNode, registerEnv bool, inheritedSensitive bool, visiting map[reflect.Type]bool) error {
	if visiting[t] {
		return fmt.Errorf("config: cyclic struct type %s in schema", t)
	}
	visiting[t] = true
	defer delete(visiting, t)

	for field := range t.Fields() {
		tagName, squash, ignored := parseKoanfTag(field)
		if ignored {
			continue
		}
		if !field.IsExported() && !squash {
			continue
		}

		ft := derefType(field.Type)
		fieldSensitive := inheritedSensitive || parseSensitiveTag(field)

		if squash {
			if ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
				if err := s.walkStruct(ft, keyPrefix, node, registerEnv, fieldSensitive, visiting); err != nil {
					return err
				}
				continue
			}
			if tagName == "" {
				tagName = field.Name
			}
		}

		segment := tagName
		if segment == "" {
			segment = field.Name
		}

		fullKey := segment
		if keyPrefix != "" {
			fullKey = keyPrefix + keyDelim + segment
		}

		if ft.Kind() == reflect.Map {
			elemNode, err := s.buildElemNode(ft.Elem(), fieldSensitive, visiting)
			if err != nil {
				return err
			}
			node.children[segment] = &schemaNode{
				kind:      nodeMap,
				sensitive: fieldSensitive,
				elemNode:  elemNode,
			}
			continue
		}

		if ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
			elemNode, err := s.buildElemNode(ft.Elem(), fieldSensitive, visiting)
			if err != nil {
				return err
			}
			node.children[segment] = &schemaNode{
				kind:      nodeSlice,
				sensitive: fieldSensitive,
				elemNode:  elemNode,
			}
			if registerEnv {
				if err := s.registerEnvField(fullKey, ft, fieldSensitive); err != nil {
					return err
				}
			}
			continue
		}

		if ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
			child, ok := node.children[segment]
			if !ok {
				child = &schemaNode{
					kind:      nodeStruct,
					sensitive: fieldSensitive,
					children:  make(map[string]*schemaNode),
				}
				node.children[segment] = child
			} else if fieldSensitive {
				child.sensitive = true
			}
			if err := s.walkStruct(ft, fullKey, child, registerEnv, fieldSensitive, visiting); err != nil {
				return err
			}
			continue
		}

		node.children[segment] = &schemaNode{
			kind:      nodeLeaf,
			sensitive: fieldSensitive,
		}
		if registerEnv {
			if err := s.registerEnvField(fullKey, ft, fieldSensitive); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *structSchema) buildElemNode(t reflect.Type, inheritedSensitive bool, visiting map[reflect.Type]bool) (*schemaNode, error) {
	et := derefType(t)
	switch et.Kind() {
	case reflect.Map:
		if visiting[et] {
			return nil, fmt.Errorf("config: cyclic type %s in schema", et)
		}
		visiting[et] = true
		defer delete(visiting, et)
		elemNode, err := s.buildElemNode(et.Elem(), inheritedSensitive, visiting)
		if err != nil {
			return nil, err
		}
		return &schemaNode{
			kind:      nodeMap,
			sensitive: inheritedSensitive,
			elemNode:  elemNode,
		}, nil
	case reflect.Slice, reflect.Array:
		if visiting[et] {
			return nil, fmt.Errorf("config: cyclic type %s in schema", et)
		}
		visiting[et] = true
		defer delete(visiting, et)
		elemNode, err := s.buildElemNode(et.Elem(), inheritedSensitive, visiting)
		if err != nil {
			return nil, err
		}
		return &schemaNode{
			kind:      nodeSlice,
			sensitive: inheritedSensitive,
			elemNode:  elemNode,
		}, nil
	case reflect.Struct:
		if implementsTextUnmarshaler(et) {
			return nil, nil
		}
		structNode := &schemaNode{
			kind:      nodeStruct,
			sensitive: inheritedSensitive,
			children:  make(map[string]*schemaNode),
		}
		if err := s.walkStruct(et, "", structNode, false, inheritedSensitive, visiting); err != nil {
			return nil, err
		}
		return structNode, nil
	default:
		return nil, nil
	}
}

func (s *structSchema) registerEnvField(fullKey string, fieldType reflect.Type, sensitive bool) error {
	envName := deriveEnvName(s.envPrefix, fullKey)
	if existing, exists := s.envByName[envName]; exists {
		return fmt.Errorf(
			"config: duplicate environment variable %q mapped from both %q and %q",
			envName, existing.keyPath, fullKey,
		)
	}
	spec := fieldSpec{
		keyPath:   fullKey,
		envName:   envName,
		fieldType: fieldType,
		sensitive: sensitive,
	}
	s.envFields = append(s.envFields, spec)
	s.envByName[envName] = spec
	return nil
}

func (s *structSchema) validateRawMap(layer Layer, filePath string, raw map[string]any) error {
	var unknown []string
	s.root.validateRawMap(raw, "", &unknown)
	if len(unknown) > 0 {
		sort.Strings(unknown)
		errs := make([]*FieldError, 0, len(unknown))
		for _, keyPath := range unknown {
			errs = append(errs, &FieldError{
				Stage: StageDecode,
				Field: keyPath,
				Source: Source{
					Layer: layer,
					Key:   keyPath,
					File:  filePath,
				},
				Message: "unknown key",
			})
		}
		return &Error{
			Stage:  StageDecode,
			Errors: errs,
		}
	}
	return nil
}

func (s *structSchema) collectRawSecrets(raw map[string]any, scrubber *secretScrubber) {
	if s == nil || s.root == nil || len(raw) == 0 || scrubber == nil {
		return
	}
	s.root.collectRawSecrets(raw, false, scrubber)
}

func (n *schemaNode) validateRawMap(raw map[string]any, prefix string, unknown *[]string) {
	for k, v := range raw {
		keyPath := k
		if prefix != "" {
			keyPath = prefix + keyDelim + k
		}

		child, ok := n.children[k]
		if !ok {
			*unknown = append(*unknown, keyPath)
			continue
		}

		child.walkNestedRawMaps(v, keyPath, func(target *schemaNode, nested map[string]any, nestedPath string) {
			target.validateRawMap(nested, nestedPath, unknown)
		})
	}
}

func (n *schemaNode) collectRawSecrets(raw map[string]any, sensitive bool, scrubber *secretScrubber) {
	for k, v := range raw {
		child := n.children[k]
		if child == nil {
			continue
		}
		if sensitive || child.sensitive {
			scrubber.addRawValue(v)
			continue
		}
		child.walkNestedRawMaps(v, "", func(target *schemaNode, nested map[string]any, _ string) {
			target.collectRawSecrets(nested, false, scrubber)
		})
	}
}

func (n *schemaNode) walkNestedRawMaps(v any, keyPath string, visit func(target *schemaNode, nested map[string]any, nestedPath string)) {
	if v == nil {
		return
	}
	switch n.kind {
	case nodeStruct:
		if nested, ok := v.(map[string]any); ok {
			visit(n, nested, keyPath)
		}
	case nodeMap:
		if n.elemNode == nil {
			return
		}
		if entries, ok := v.(map[string]any); ok {
			for mapKey, mapVal := range entries {
				nestedPath := ""
				if keyPath != "" {
					nestedPath = keyPath + keyDelim + mapKey
				}
				n.elemNode.walkNestedRawMaps(mapVal, nestedPath, visit)
			}
			return
		}
		rv := reflect.ValueOf(v)
		if rv.Kind() != reflect.Map || rv.Type().Key().Kind() != reflect.String {
			return
		}
		iter := rv.MapRange()
		for iter.Next() {
			nestedPath := ""
			if keyPath != "" {
				nestedPath = keyPath + keyDelim + iter.Key().String()
			}
			n.elemNode.walkNestedRawMaps(iter.Value().Interface(), nestedPath, visit)
		}
	case nodeSlice:
		if n.elemNode == nil {
			return
		}
		if items, ok := v.([]any); ok {
			for idx, item := range items {
				nestedPath := ""
				if keyPath != "" {
					nestedPath = fmt.Sprintf("%s[%d]", keyPath, idx)
				}
				n.elemNode.walkNestedRawMaps(item, nestedPath, visit)
			}
			return
		}
		rv := reflect.ValueOf(v)
		if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
			return
		}
		for idx := range rv.Len() {
			nestedPath := ""
			if keyPath != "" {
				nestedPath = fmt.Sprintf("%s[%d]", keyPath, idx)
			}
			n.elemNode.walkNestedRawMaps(rv.Index(idx).Interface(), nestedPath, visit)
		}
	}
}

func parseKoanfTag(field reflect.StructField) (name string, squash bool, ignored bool) {
	raw := field.Tag.Get("koanf")
	parts := strings.Split(raw, ",")
	name = parts[0]
	if name == "-" {
		return "", false, true
	}
	squash = slices.Contains(parts[1:], "squash")
	return name, squash, false
}

func parseSensitiveTag(field reflect.StructField) bool {
	return strings.EqualFold(strings.TrimSpace(field.Tag.Get("sensitive")), "true")
}

func (s *structSchema) isSensitivePath(fieldPath string) bool {
	_, sensitive := s.resolveFieldPath(fieldPath)
	return sensitive
}

func (s *structSchema) resolveFieldPath(fieldPath string) (string, bool) {
	if s == nil || s.root == nil || fieldPath == "" {
		return fieldPath, false
	}
	segments := splitNamespaceSegments(fieldPath)
	cur := s.root
	sensitive := cur.sensitive
	out := make([]string, 0, len(segments))

	for _, seg := range segments {
		if cur == nil {
			out = append(out, seg)
			continue
		}
		if cur.sensitive {
			sensitive = true
		}

		base, indices := splitSegmentIndices(seg)
		if base != "" {
			for cur != nil && cur.kind == nodeSlice {
				if cur.sensitive {
					sensitive = true
				}
				cur = cur.elemNode
			}
			if cur == nil {
				out = append(out, seg)
				continue
			}
			if cur.sensitive {
				sensitive = true
			}
			switch cur.kind {
			case nodeStruct:
				child, ok := cur.children[base]
				if !ok {
					out = append(out, seg)
					cur = nil
					continue
				}
				if child.sensitive {
					sensitive = true
				}
				out = append(out, base)
				cur = child
			case nodeMap:
				out = append(out, base)
				cur = cur.elemNode
				if cur != nil && cur.sensitive {
					sensitive = true
				}
			default:
				out = append(out, seg)
				cur = nil
				continue
			}
		}

		for _, idx := range indices {
			if cur == nil {
				appendBracketSegment(&out, idx)
				continue
			}
			if cur.sensitive {
				sensitive = true
			}
			switch cur.kind {
			case nodeMap:
				out = append(out, idx)
				cur = cur.elemNode
			case nodeSlice:
				appendBracketSegment(&out, idx)
				cur = cur.elemNode
			default:
				appendBracketSegment(&out, idx)
				cur = nil
			}
			if cur != nil && cur.sensitive {
				sensitive = true
			}
		}
	}

	return strings.Join(out, keyDelim), sensitive
}

func appendBracketSegment(out *[]string, idx string) {
	bracket := "[" + idx + "]"
	if len(*out) == 0 {
		*out = append(*out, bracket)
		return
	}
	(*out)[len(*out)-1] += bracket
}

func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func implementsTextUnmarshaler(t reflect.Type) bool {
	if t.Implements(textUnmarshalerType) {
		return true
	}
	return reflect.PointerTo(t).Implements(textUnmarshalerType)
}

func normalizeEnvPrefix(prefix string) string {
	s := normalizeEnvSegment(prefix)
	return strings.Trim(s, "_")
}

func deriveEnvName(normalizedPrefix, keyPath string) string {
	normKey := normalizeEnvSegment(keyPath)
	if normalizedPrefix == "" {
		return normKey
	}
	return normalizedPrefix + "_" + normKey
}

func normalizeEnvSegment(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		switch {
		case c == '.' || c == '-':
			b.WriteByte('_')
		case c >= 'a' && c <= 'z':
			b.WriteByte(c - ('a' - 'A'))
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
