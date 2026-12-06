package config

import (
	"encoding"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

var textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()

type secretScrubber struct {
	secrets []string
}

func newSecretScrubber(secrets ...string) *secretScrubber {
	seen := make(map[string]struct{}, len(secrets))
	out := make([]string, 0, len(secrets))
	for _, s := range secrets {
		for _, variant := range secretVariants(s) {
			if _, dup := seen[variant]; dup {
				continue
			}
			seen[variant] = struct{}{}
			out = append(out, variant)
		}
	}
	sortSecretsDesc(out)
	return &secretScrubber{secrets: out}
}

func (s *secretScrubber) add(val string) {
	if s == nil || val == "" {
		return
	}
	added := false
	for _, variant := range secretVariants(val) {
		if slices.Contains(s.secrets, variant) {
			continue
		}
		s.secrets = append(s.secrets, variant)
		added = true
	}
	if added {
		sortSecretsDesc(s.secrets)
	}
}

func secretVariants(val string) []string {
	if val == "" {
		return nil
	}
	variants := []string{val}
	if quoted := strconv.Quote(val); len(quoted) >= 2 {
		if escaped := quoted[1 : len(quoted)-1]; escaped != val {
			variants = append(variants, escaped)
		}
	}
	if ascii := strconv.QuoteToASCII(val); len(ascii) >= 2 {
		if escaped := ascii[1 : len(ascii)-1]; !slices.Contains(variants, escaped) {
			variants = append(variants, escaped)
		}
	}
	return variants
}

func sortSecretsDesc(secrets []string) {
	sort.Slice(secrets, func(i, j int) bool {
		if len(secrets[i]) != len(secrets[j]) {
			return len(secrets[i]) > len(secrets[j])
		}
		return secrets[i] < secrets[j]
	})
}

func (s *secretScrubber) containsSecret(msg string) bool {
	if s == nil || len(s.secrets) == 0 || msg == "" {
		return false
	}
	for _, secret := range s.secrets {
		if strings.Contains(msg, secret) {
			return true
		}
	}
	return false
}

func (s *secretScrubber) scrubString(msg string) string {
	if s == nil || len(s.secrets) == 0 || msg == "" {
		return msg
	}
	out := msg
	for _, secret := range s.secrets {
		if strings.Contains(out, secret) {
			out = strings.ReplaceAll(out, secret, RedactedValue)
		}
	}
	return out
}

func (s *secretScrubber) scrubError(err error) error {
	_, scrubbed := s.scrubErrorWithStatus(err)
	return scrubbed
}

func (s *secretScrubber) scrubErrorWithStatus(err error) (bool, error) {
	if err == nil || s == nil || len(s.secrets) == 0 {
		return false, err
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		subs := multi.Unwrap()
		changed := false
		scrubbedSubs := make([]error, len(subs))
		for i, sub := range subs {
			subChanged, scrubbed := s.scrubErrorWithStatus(sub)
			if subChanged {
				changed = true
			}
			scrubbedSubs[i] = scrubbed
		}
		if !changed && !s.containsSecret(err.Error()) {
			return false, err
		}
		return true, errors.Join(scrubbedSubs...)
	}

	if inner := errors.Unwrap(err); inner != nil {
		innerChanged, scrubbedInner := s.scrubErrorWithStatus(inner)
		rawMsg := err.Error()
		if !innerChanged && !s.containsSecret(rawMsg) {
			return false, err
		}
		return true, &redactedError{
			msg:   s.scrubString(rawMsg),
			cause: scrubbedInner,
		}
	}

	rawMsg := err.Error()
	if !s.containsSecret(rawMsg) {
		return false, err
	}
	return true, errors.New(s.scrubString(rawMsg))
}

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string {
	return e.msg
}

func (e *redactedError) Unwrap() error {
	return e.cause
}

func (s *secretScrubber) collectFromStruct(dst any) {
	if s == nil || dst == nil {
		return
	}
	visited := make(map[visitKey]bool)
	collectStructValueSecrets(reflect.ValueOf(dst), false, visited, s)
}

func collectStructValueSecrets(v reflect.Value, sensitive bool, visited map[visitKey]bool, scrubber *secretScrubber) {
	if !v.IsValid() {
		return
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return
		}
		if v.Kind() == reflect.Pointer {
			key := visitKey{kind: reflect.Pointer, ptr: v.Pointer(), typ: v.Type()}
			if visited[key] {
				return
			}
			visited[key] = true
			defer delete(visited, key)
		}
		v = v.Elem()
	}

	if sensitive {
		extractValueSecrets(v, visited, scrubber)
		return
	}

	switch v.Kind() {
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			if parseSensitiveTag(field) {
				collectStructValueSecrets(v.Field(i), true, visited, scrubber)
				continue
			}
			_, squash, ignored := parseKoanfTag(field)
			if ignored {
				continue
			}
			if !field.IsExported() && !squash {
				continue
			}
			collectStructValueSecrets(v.Field(i), false, visited, scrubber)
		}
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
		for i := range v.Len() {
			collectStructValueSecrets(v.Index(i), false, visited, scrubber)
		}
	case reflect.Array:
		for i := range v.Len() {
			collectStructValueSecrets(v.Index(i), false, visited, scrubber)
		}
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
		iter := v.MapRange()
		for iter.Next() {
			collectStructValueSecrets(iter.Value(), false, visited, scrubber)
		}
	}
}

func extractValueSecrets(v reflect.Value, visited map[visitKey]bool, scrubber *secretScrubber) {
	if !v.IsValid() {
		return
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return
		}
		if v.Kind() == reflect.Pointer {
			key := visitKey{kind: reflect.Pointer, ptr: v.Pointer(), typ: v.Type()}
			if visited[key] {
				return
			}
			visited[key] = true
			defer delete(visited, key)
		}
		v = v.Elem()
	}

	if v.CanInterface() {
		if v.Type() == durationType {
			if d := v.Interface().(time.Duration); d != 0 {
				scrubber.add(d.String())
			}
			return
		}
		if text, ok := marshalTextIfSupported(v); ok {
			if text != "" {
				scrubber.add(text)
			}
			return
		}
	}

	switch v.Kind() {
	case reflect.String:
		if s := v.String(); s != "" {
			scrubber.add(s)
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if n := v.Int(); n != 0 {
			scrubber.add(strconv.FormatInt(n, 10))
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if n := v.Uint(); n != 0 {
			scrubber.add(strconv.FormatUint(n, 10))
		}
	case reflect.Float32, reflect.Float64:
		if f := v.Float(); f != 0 {
			scrubber.add(fmt.Sprint(f))
		}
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
		for i := range v.Len() {
			extractValueSecrets(v.Index(i), visited, scrubber)
		}
	case reflect.Array:
		for i := range v.Len() {
			extractValueSecrets(v.Index(i), visited, scrubber)
		}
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
		iter := v.MapRange()
		for iter.Next() {
			extractValueSecrets(iter.Value(), visited, scrubber)
		}
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			_, squash, ignored := parseKoanfTag(field)
			if ignored {
				continue
			}
			if !field.IsExported() && !squash {
				continue
			}
			extractValueSecrets(v.Field(i), visited, scrubber)
		}
	}
}

func marshalTextIfSupported(v reflect.Value) (string, bool) {
	if v.CanAddr() && v.Addr().CanInterface() && v.Addr().Type().Implements(textMarshalerType) {
		if b, err := v.Addr().Interface().(encoding.TextMarshaler).MarshalText(); err == nil {
			return string(b), true
		}
		return "", true
	}
	if v.CanInterface() && v.Type().Implements(textMarshalerType) {
		if b, err := v.Interface().(encoding.TextMarshaler).MarshalText(); err == nil {
			return string(b), true
		}
		return "", true
	}
	if v.CanInterface() && !v.CanAddr() && reflect.PointerTo(v.Type()).Implements(textMarshalerType) {
		cp := reflect.New(v.Type())
		cp.Elem().Set(v)
		if b, err := cp.Interface().(encoding.TextMarshaler).MarshalText(); err == nil {
			return string(b), true
		}
		return "", true
	}
	return "", false
}

func (s *secretScrubber) addRawValue(v any) {
	switch val := v.(type) {
	case nil:
		return
	case string:
		s.add(val)
	case []string:
		for _, item := range val {
			s.add(item)
		}
	case []any:
		for _, item := range val {
			s.addRawValue(item)
		}
	case map[string]any:
		for _, mv := range val {
			s.addRawValue(mv)
		}
	default:
		rv := reflect.ValueOf(v)
		if rv.IsValid() && !rv.IsZero() && rv.Kind() != reflect.Bool {
			s.add(fmt.Sprint(v))
		}
	}
}
