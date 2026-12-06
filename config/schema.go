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
			mapNode := &schemaNode{
				kind:      nodeMap,
				sensitive: fieldSensitive,
			}
			elemType := derefType(ft.Elem())
			if elemType.Kind() == reflect.Struct && !implementsTextUnmarshaler(elemType) {
				mapNode.elemNode = &schemaNode{
					kind:      nodeStruct,
					sensitive: fieldSensitive,
					children:  make(map[string]*schemaNode),
				}
				if err := s.walkStruct(elemType, "", mapNode.elemNode, false, fieldSensitive, visiting); err != nil {
					return err
				}
			}
			node.children[segment] = mapNode
			continue
		}

		if ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
			sliceNode := &schemaNode{
				kind:      nodeSlice,
				sensitive: fieldSensitive,
			}
			elemType := derefType(ft.Elem())
			if elemType.Kind() == reflect.Struct && !implementsTextUnmarshaler(elemType) {
				sliceNode.elemNode = &schemaNode{
					kind:      nodeStruct,
					sensitive: fieldSensitive,
					children:  make(map[string]*schemaNode),
				}
				if err := s.walkStruct(elemType, "", sliceNode.elemNode, false, fieldSensitive, visiting); err != nil {
					return err
				}
			}
			node.children[segment] = sliceNode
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
	switch n.kind {
	case nodeStruct:
		if nested, ok := v.(map[string]any); ok {
			visit(n, nested, keyPath)
		}
	case nodeMap:
		if n.elemNode == nil {
			return
		}
		entries, ok := v.(map[string]any)
		if !ok {
			return
		}
		for mapKey, mapVal := range entries {
			if nested, ok := mapVal.(map[string]any); ok {
				nestedPath := ""
				if keyPath != "" {
					nestedPath = keyPath + keyDelim + mapKey
				}
				visit(n.elemNode, nested, nestedPath)
			}
		}
	case nodeSlice:
		if n.elemNode == nil {
			return
		}
		items, ok := v.([]any)
		if !ok {
			return
		}
		for idx, item := range items {
			if nested, ok := item.(map[string]any); ok {
				nestedPath := ""
				if keyPath != "" {
					nestedPath = fmt.Sprintf("%s[%d]", keyPath, idx)
				}
				visit(n.elemNode, nested, nestedPath)
			}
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

func (s *structSchema) normalizeFieldPath(fieldPath string) string {
	if s == nil || s.root == nil || fieldPath == "" {
		return fieldPath
	}
	segments := splitNamespaceSegments(fieldPath)
	cur := s.root
	out := make([]string, 0, len(segments))

	for i := 0; i < len(segments); i++ {
		seg := segments[i]
		if cur == nil {
			out = append(out, seg)
			continue
		}
		name, idx, hasIdx := splitSegmentIndex(seg)
		child, ok := cur.children[name]
		if !ok {
			out = append(out, seg)
			cur = nil
			continue
		}
		switch child.kind {
		case nodeMap:
			if hasIdx {
				out = append(out, name, idx)
				cur = child.elemNode
			} else {
				out = append(out, name)
				if i+1 < len(segments) {
					i++
					out = append(out, segments[i])
					cur = child.elemNode
				} else {
					cur = nil
				}
			}
		case nodeSlice:
			if hasIdx {
				out = append(out, name+"["+idx+"]")
				cur = child.elemNode
			} else {
				out = append(out, name)
				cur = child.elemNode
			}
		case nodeStruct:
			out = append(out, name)
			cur = child
		default:
			out = append(out, seg)
			cur = nil
		}
	}
	return strings.Join(out, keyDelim)
}

func (s *structSchema) isSensitivePath(fieldPath string) bool {
	if s == nil || s.root == nil || fieldPath == "" {
		return false
	}
	segments := splitNamespaceSegments(fieldPath)
	cur := s.root

	for i := 0; i < len(segments); i++ {
		if cur == nil {
			return false
		}
		if cur.sensitive {
			return true
		}
		name, _, hasIdx := splitSegmentIndex(segments[i])
		child, ok := cur.children[name]
		if !ok {
			return false
		}
		if child.sensitive {
			return true
		}
		switch child.kind {
		case nodeStruct:
			cur = child
		case nodeMap:
			if !hasIdx && i+1 < len(segments) {
				i++
			}
			cur = child.elemNode
		case nodeSlice:
			cur = child.elemNode
		default:
			return child.sensitive
		}
	}
	return cur != nil && cur.sensitive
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
