package config

import (
	"encoding"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/koanf/v2"
)

var durationType = reflect.TypeFor[time.Duration]()

func loadEnvValues(lctx *loadContext, overrideK *koanf.Koanf) (map[string]any, error) {
	values := make(map[string]any)
	for _, spec := range lctx.schema.envFields {
		raw, ok := os.LookupEnv(spec.envName)
		if !ok {
			continue
		}
		if spec.sensitive {
			lctx.scrubber.add(raw)
		}
		if isOverriddenByHigherLayer(overrideK, spec.keyPath) {
			continue
		}
		parsed, err := parseEnvValue(spec, raw)
		if err != nil {
			return nil, err
		}
		values[spec.keyPath] = parsed
		lctx.sources.recordEnv(spec.keyPath, spec.envName)
	}
	return values, nil
}

func isOverriddenByHigherLayer(overrideK *koanf.Koanf, keyPath string) bool {
	if overrideK == nil {
		return false
	}
	if overrideK.Exists(keyPath) {
		return true
	}
	parts := strings.Split(keyPath, keyDelim)
	for i := 1; i < len(parts); i++ {
		prefix := strings.Join(parts[:i], keyDelim)
		if overrideK.Exists(prefix) {
			if _, isMap := overrideK.Get(prefix).(map[string]any); !isMap {
				return true
			}
		}
	}
	return false
}

func validatePrefixedEnv(schema *structSchema) error {
	if schema.envPrefix == "" {
		return nil
	}

	matchPrefix := schema.envPrefix + "_"
	var unknown []string
	for _, entry := range os.Environ() {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(name, matchPrefix) {
			continue
		}
		if _, known := schema.envByName[name]; !known {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		errs := make([]*FieldError, 0, len(unknown))
		for _, name := range unknown {
			errs = append(errs, &FieldError{
				Stage: StageDecode,
				Source: Source{
					Layer: LayerEnv,
					Key:   name,
				},
				Message: fmt.Sprintf("unknown environment variable with prefix %q", matchPrefix),
			})
		}
		return &Error{
			Stage:  StageDecode,
			Errors: errs,
		}
	}
	return nil
}

func parseEnvValue(spec fieldSpec, raw string) (any, error) {
	targetType := spec.fieldType
	if targetType == durationType {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return nil, envParseError(spec, "duration", err)
		}
		return d, nil
	}

	if implementsTextUnmarshaler(targetType) {
		ptr := reflect.New(targetType)
		u := ptr.Interface().(encoding.TextUnmarshaler)
		if err := u.UnmarshalText([]byte(raw)); err != nil {
			return nil, envParseError(spec, "value", err)
		}
		return raw, nil
	}

	switch targetType.Kind() {
	case reflect.String:
		return raw, nil

	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, envParseError(spec, "bool", err)
		}
		return b, nil

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, targetType.Bits())
		if err != nil {
			return nil, envParseError(spec, "integer", err)
		}
		return n, nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n, err := strconv.ParseUint(raw, 10, targetType.Bits())
		if err != nil {
			return nil, envParseError(spec, "unsigned integer", err)
		}
		return n, nil

	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(raw, targetType.Bits())
		if err != nil {
			return nil, envParseError(spec, "float", err)
		}
		return f, nil

	case reflect.Slice:
		if targetType.Elem().Kind() == reflect.String {
			return parseStringSlice(raw), nil
		}
		return nil, envDecodeError(spec, fmt.Sprintf("unsupported slice element type %s", targetType.Elem()), nil)

	default:
		return nil, envDecodeError(spec, fmt.Sprintf("unsupported type %s", targetType), nil)
	}
}

func envParseError(spec fieldSpec, kindLabel string, err error) error {
	if spec.sensitive {
		return envDecodeError(spec, fmt.Sprintf("invalid %s value %s", kindLabel, RedactedValue), nil)
	}
	return envDecodeError(spec, fmt.Sprintf("invalid %s: %v", kindLabel, err), err)
}

func envDecodeError(spec fieldSpec, msg string, cause error) error {
	return &Error{
		Stage: StageDecode,
		Errors: []*FieldError{
			{
				Stage: StageDecode,
				Field: spec.keyPath,
				Source: Source{
					Layer: LayerEnv,
					Key:   spec.envName,
				},
				Sensitive: spec.sensitive,
				Message:   msg,
				Err:       cause,
			},
		},
	}
}

func parseStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
