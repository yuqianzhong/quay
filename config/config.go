package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"strconv"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

const keyDelim = "."

type loadContext struct {
	sources  *sourceTracker
	schema   *structSchema
	scrubber *secretScrubber
}

type loadOptions struct {
	filePath  string
	envPrefix string
	overrides []map[string]any
}

// Option 用于配置单次 Load 调用的行为。
type Option func(*loadOptions)

// WithFile 指定可选的 YAML 配置文件路径。
// 路径为空时跳过 YAML 配置层。
func WithFile(path string) Option {
	return func(o *loadOptions) {
		o.filePath = path
	}
}

// WithEnvPrefix 指定从目标结构体 schema 推导环境变量名时使用的应用前缀。
func WithEnvPrefix(prefix string) Option {
	return func(o *loadOptions) {
		o.envPrefix = prefix
	}
}

// WithOverrides 提供作为最高优先级配置层的显式键值覆盖。
// 同时支持点分键名（如 "http.bind-port"）和嵌套 map。
func WithOverrides(overrides map[string]any) Option {
	return func(o *loadOptions) {
		if len(overrides) > 0 {
			o.overrides = append(o.overrides, overrides)
		}
	}
}

// Load 按优先级从低到高依次合并各配置层并填充 dst：预填充的结构体默认值、
// YAML 文件、环境变量以及显式覆盖；随后按“类型解码与未知键检查 → 结构体标签校验
// → 深度优先递归执行可选 [Validator] 校验”顺序完成启动校验。
//
// 所有解码错误与校验错误均包装为结构化的 [*Error]（内含 [*FieldError]），
// 保留字段路径与配置来源，并将标注为 sensitive:"true" 的敏感字段值替换为 [RedactedValue]。
// 每次调用均使用独立的 Koanf v2 与校验器实例，不共享包级状态。
func Load(dst any, opts ...Option) error {
	structType, err := validateTarget(dst)
	if err != nil {
		return err
	}

	var cfg loadOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	schema, err := buildSchema(structType, cfg.envPrefix)
	if err != nil {
		return err
	}

	k := koanf.New(keyDelim)
	lctx := &loadContext{
		sources:  newSourceTracker(),
		schema:   schema,
		scrubber: newSecretScrubber(),
	}
	lctx.scrubber.collectFromStruct(dst)

	if cfg.filePath != "" {
		yamlK := koanf.New(keyDelim)
		if err := yamlK.Load(file.Provider(cfg.filePath), yaml.Parser()); err != nil {
			return fmt.Errorf("config: load yaml file %q: %w", cfg.filePath, err)
		}
		yamlRaw := yamlK.Raw()
		if err := schema.validateRawMap(LayerYAML, cfg.filePath, yamlRaw); err != nil {
			return err
		}
		if err := k.Merge(yamlK); err != nil {
			return fmt.Errorf("config: merge yaml file %q: %w", cfg.filePath, err)
		}
		lctx.sources.recordMap(LayerYAML, cfg.filePath, yamlRaw, "")
	}

	if err := validatePrefixedEnv(lctx.schema); err != nil {
		return err
	}

	var overrideK *koanf.Koanf
	if len(cfg.overrides) > 0 {
		overrideK = koanf.New(keyDelim)
		for _, layer := range cfg.overrides {
			ovK := koanf.New(keyDelim)
			if err := ovK.Load(confmap.Provider(layer, keyDelim), nil); err != nil {
				return fmt.Errorf("config: load overrides: %w", err)
			}
			ovRaw := ovK.Raw()
			if err := schema.validateRawMap(LayerOverride, "", ovRaw); err != nil {
				return err
			}
			if err := overrideK.Merge(ovK); err != nil {
				return fmt.Errorf("config: merge overrides: %w", err)
			}
		}
	}

	envValues, err := loadEnvValues(lctx, overrideK)
	if err != nil {
		return err
	}
	if len(envValues) > 0 {
		if err := k.Load(confmap.Provider(envValues, keyDelim), nil); err != nil {
			return fmt.Errorf("config: load env: %w", err)
		}
	}

	if overrideK != nil {
		if err := k.Merge(overrideK); err != nil {
			return fmt.Errorf("config: merge overrides: %w", err)
		}
		lctx.sources.recordMap(LayerOverride, "", overrideK.Raw(), "")
	}

	lctx.schema.collectRawSecrets(k.Raw(), lctx.scrubber)

	if err := unmarshal(k, dst, lctx); err != nil {
		return err
	}

	lctx.scrubber.collectFromStruct(dst)

	if err := validateStructTags(dst, structType, lctx); err != nil {
		return err
	}

	return validateCustom(dst, lctx)
}

func validateTarget(dst any) (reflect.Type, error) {
	if dst == nil {
		return nil, errors.New("config: dst must be a non-nil pointer to a struct")
	}
	v := reflect.ValueOf(dst)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return nil, fmt.Errorf("config: dst must be a non-nil pointer to a struct, got %T", dst)
	}
	return v.Elem().Type(), nil
}

func unmarshal(k *koanf.Koanf, dst any, lctx *loadContext) error {
	raw := k.Raw()
	dstVal := reflect.ValueOf(dst)
	saved := captureMapDefaults(dstVal, raw)
	prepareDstForUnmarshal(dstVal, raw)
	decoderCfg := &mapstructure.DecoderConfig{
		Result:           dst,
		TagName:          "koanf",
		Squash:           false,
		ErrorUnused:      true,
		WeaklyTypedInput: false,
		MatchName: func(mapKey, fieldName string) bool {
			return mapKey == fieldName
		},
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			checkIntegerRangeHookFunc(),
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.TextUnmarshallerHookFunc(),
		),
	}
	if err := k.UnmarshalWithConf("", dst, koanf.UnmarshalConf{
		Tag:           "koanf",
		DecoderConfig: decoderCfg,
	}); err != nil {
		return wrapDecodeError(err, lctx)
	}
	restoreMapDefaults(dstVal, saved, raw)
	return nil
}

func prepareDstForUnmarshal(dstVal reflect.Value, raw map[string]any) {
	if !dstVal.IsValid() || len(raw) == 0 {
		return
	}
	for dstVal.Kind() == reflect.Pointer {
		if dstVal.IsNil() {
			return
		}
		dstVal = dstVal.Elem()
	}
	if dstVal.Kind() != reflect.Struct || implementsTextUnmarshaler(dstVal.Type()) {
		return
	}

	t := dstVal.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		tagName, squash, ignored := parseKoanfTag(field)
		if ignored || (!field.IsExported() && !squash) {
			continue
		}
		fv := dstVal.Field(i)
		ft := derefType(field.Type)
		if squash && ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
			prepareDstForUnmarshal(fv, raw)
			continue
		}
		segment := tagName
		if segment == "" {
			segment = field.Name
		}
		rawVal, exists := raw[segment]
		if !exists {
			continue
		}
		if rawVal == nil || ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
			if fv.CanSet() {
				fv.SetZero()
			}
			continue
		}
		if nestedRaw, ok := rawVal.(map[string]any); ok {
			prepareDstForUnmarshal(fv, nestedRaw)
		}
	}
}

type savedMapDefaults struct {
	entries  map[string]reflect.Value
	children map[string]*savedMapDefaults
}

func captureMapDefaults(dstVal reflect.Value, raw map[string]any) *savedMapDefaults {
	if !dstVal.IsValid() || len(raw) == 0 {
		return nil
	}
	for dstVal.Kind() == reflect.Pointer {
		if dstVal.IsNil() {
			return nil
		}
		dstVal = dstVal.Elem()
	}

	switch dstVal.Kind() {
	case reflect.Struct:
		t := dstVal.Type()
		if implementsTextUnmarshaler(t) {
			return nil
		}
		var out *savedMapDefaults
		for i := range t.NumField() {
			field := t.Field(i)
			tagName, squash, ignored := parseKoanfTag(field)
			if ignored || (!field.IsExported() && !squash) {
				continue
			}
			fv := dstVal.Field(i)
			ft := derefType(field.Type)
			if squash && ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
				if sub := captureMapDefaults(fv, raw); sub != nil {
					if out == nil {
						out = &savedMapDefaults{children: make(map[string]*savedMapDefaults)}
					}
					maps.Copy(out.children, sub.children)
				}
				continue
			}
			segment := tagName
			if segment == "" {
				segment = field.Name
			}
			nestedRaw, ok := raw[segment].(map[string]any)
			if !ok {
				continue
			}
			if sub := captureMapDefaults(fv, nestedRaw); sub != nil {
				if out == nil {
					out = &savedMapDefaults{children: make(map[string]*savedMapDefaults)}
				}
				out.children[segment] = sub
			}
		}
		return out

	case reflect.Map:
		if dstVal.IsNil() || dstVal.Type().Key().Kind() != reflect.String {
			return nil
		}
		elemType := derefType(dstVal.Type().Elem())
		isStructElem := elemType.Kind() == reflect.Struct && !implementsTextUnmarshaler(elemType)
		if !isStructElem && elemType.Kind() != reflect.Map {
			return nil
		}
		var out *savedMapDefaults
		for k, rawVal := range raw {
			if _, ok := rawVal.(map[string]any); !ok {
				continue
			}
			mk := reflect.ValueOf(k).Convert(dstVal.Type().Key())
			existing := dstVal.MapIndex(mk)
			if !existing.IsValid() || (existing.Kind() == reflect.Pointer && existing.IsNil()) {
				continue
			}
			if out == nil {
				out = &savedMapDefaults{entries: make(map[string]reflect.Value)}
			}
			out.entries[k] = existing
		}
		return out
	}
	return nil
}

func restoreMapDefaults(dstVal reflect.Value, saved *savedMapDefaults, raw map[string]any) {
	if saved == nil || !dstVal.IsValid() {
		return
	}
	for dstVal.Kind() == reflect.Pointer {
		if dstVal.IsNil() {
			return
		}
		dstVal = dstVal.Elem()
	}

	switch dstVal.Kind() {
	case reflect.Struct:
		t := dstVal.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			tagName, squash, ignored := parseKoanfTag(field)
			if ignored || (!field.IsExported() && !squash) {
				continue
			}
			fv := dstVal.Field(i)
			ft := derefType(field.Type)
			if squash && ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
				restoreMapDefaults(fv, saved, raw)
				continue
			}
			segment := tagName
			if segment == "" {
				segment = field.Name
			}
			sub, ok := saved.children[segment]
			if !ok {
				continue
			}
			nestedRaw, ok := raw[segment].(map[string]any)
			if !ok {
				continue
			}
			restoreMapDefaults(fv, sub, nestedRaw)
		}
	case reflect.Map:
		if dstVal.IsNil() || dstVal.Type().Key().Kind() != reflect.String {
			return
		}
		for k, savedElem := range saved.entries {
			nestedRaw, ok := raw[k].(map[string]any)
			if !ok {
				continue
			}
			mk := reflect.ValueOf(k).Convert(dstVal.Type().Key())
			dstElem := dstVal.MapIndex(mk)
			if !dstElem.IsValid() {
				continue
			}
			if dstElem.Kind() == reflect.Pointer {
				mergeDefaultValue(dstElem, savedElem, nestedRaw)
				continue
			}
			elemCopy := reflect.New(dstElem.Type()).Elem()
			elemCopy.Set(dstElem)
			mergeDefaultValue(elemCopy, savedElem, nestedRaw)
			dstVal.SetMapIndex(mk, elemCopy)
		}
	}
}

func mergeDefaultValue(decoded reflect.Value, saved reflect.Value, raw map[string]any) {
	if !decoded.IsValid() || !saved.IsValid() {
		return
	}
	for decoded.Kind() == reflect.Pointer && saved.Kind() == reflect.Pointer {
		if decoded.IsNil() || saved.IsNil() {
			return
		}
		decoded = decoded.Elem()
		saved = saved.Elem()
	}

	switch decoded.Kind() {
	case reflect.Struct:
		if saved.Kind() != reflect.Struct || decoded.Type() != saved.Type() || implementsTextUnmarshaler(decoded.Type()) {
			return
		}
		t := decoded.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			tagName, squash, ignored := parseKoanfTag(field)
			df := decoded.Field(i)
			sf := saved.Field(i)
			ft := derefType(field.Type)

			if squash && ft.Kind() == reflect.Struct && !implementsTextUnmarshaler(ft) {
				if df.Kind() == reflect.Pointer {
					if sf.IsNil() {
						continue
					}
					if df.IsNil() {
						if df.CanSet() {
							df.Set(sf)
						}
						continue
					}
				}
				mergeDefaultValue(df, sf, raw)
				continue
			}
			if !df.CanSet() {
				continue
			}
			if ignored {
				df.Set(sf)
				continue
			}
			segment := tagName
			if segment == "" {
				segment = field.Name
			}
			rawVal, exists := raw[segment]
			if !exists {
				df.Set(sf)
				continue
			}
			if nestedRaw, ok := rawVal.(map[string]any); ok {
				mergeDefaultValue(df, sf, nestedRaw)
			}
		}

	case reflect.Map:
		if saved.Kind() != reflect.Map || saved.IsNil() || decoded.Type() != saved.Type() || decoded.Type().Key().Kind() != reflect.String {
			return
		}
		if decoded.IsNil() {
			if !decoded.CanSet() {
				return
			}
			decoded.Set(reflect.MakeMapWithSize(decoded.Type(), saved.Len()))
		}
		iter := saved.MapRange()
		for iter.Next() {
			mk := iter.Key()
			k := mk.String()
			sv := iter.Value()
			rawVal, exists := raw[k]
			if !exists {
				if !decoded.MapIndex(mk).IsValid() {
					decoded.SetMapIndex(mk, sv)
				}
				continue
			}
			nestedRaw, ok := rawVal.(map[string]any)
			if !ok {
				continue
			}
			dv := decoded.MapIndex(mk)
			if !dv.IsValid() {
				continue
			}
			if dv.Kind() == reflect.Pointer {
				mergeDefaultValue(dv, sv, nestedRaw)
				continue
			}
			elemCopy := reflect.New(dv.Type()).Elem()
			elemCopy.Set(dv)
			mergeDefaultValue(elemCopy, sv, nestedRaw)
			decoded.SetMapIndex(mk, elemCopy)
		}
	}
}

func checkIntegerRangeHookFunc() mapstructure.DecodeHookFuncValue {
	return func(from reflect.Value, to reflect.Value) (any, error) {
		if !from.IsValid() {
			return nil, nil
		}
		if !to.IsValid() {
			return from.Interface(), nil
		}

		src := from
		for src.Kind() == reflect.Pointer || src.Kind() == reflect.Interface {
			if src.IsNil() {
				return from.Interface(), nil
			}
			src = src.Elem()
		}

		switch to.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if err := checkSignedIntRange(src, to); err != nil {
				return nil, err
			}
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			if err := checkUnsignedIntRange(src, to); err != nil {
				return nil, err
			}
		}
		return from.Interface(), nil
	}
}

func checkSignedIntRange(src reflect.Value, dst reflect.Value) error {
	switch src.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := src.Int()
		if dst.OverflowInt(n) {
			return &mapstructure.ParseError{
				Expected: dst,
				Value:    src.Interface(),
				Err:      fmt.Errorf("%d overflows %s", n, dst.Type()),
			}
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		u := src.Uint()
		if u > math.MaxInt64 || dst.OverflowInt(int64(u)) {
			return &mapstructure.ParseError{
				Expected: dst,
				Value:    src.Interface(),
				Err:      fmt.Errorf("%d overflows %s", u, dst.Type()),
			}
		}
	case reflect.Float32, reflect.Float64:
		f := src.Float()
		bits := dst.Type().Bits()
		minVal := -math.Ldexp(1, bits-1)
		maxExcl := math.Ldexp(1, bits-1)
		if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) < minVal || math.Trunc(f) >= maxExcl {
			return &mapstructure.ParseError{
				Expected: dst,
				Value:    src.Interface(),
				Err:      fmt.Errorf("%g overflows %s", f, dst.Type()),
			}
		}
	case reflect.String:
		if jn, ok := reflect.TypeAssert[json.Number](src); ok {
			if n, err := jn.Int64(); err == nil && dst.OverflowInt(n) {
				return &mapstructure.ParseError{
					Expected: dst,
					Value:    src.Interface(),
					Err:      fmt.Errorf("%d overflows %s", n, dst.Type()),
				}
			}
		}
	}
	return nil
}

func checkUnsignedIntRange(src reflect.Value, dst reflect.Value) error {
	switch src.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := src.Int()
		if n < 0 || dst.OverflowUint(uint64(n)) {
			return &mapstructure.ParseError{
				Expected: dst,
				Value:    src.Interface(),
				Err:      fmt.Errorf("%d overflows %s", n, dst.Type()),
			}
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		u := src.Uint()
		if dst.OverflowUint(u) {
			return &mapstructure.ParseError{
				Expected: dst,
				Value:    src.Interface(),
				Err:      fmt.Errorf("%d overflows %s", u, dst.Type()),
			}
		}
	case reflect.Float32, reflect.Float64:
		f := src.Float()
		maxExcl := math.Ldexp(1, dst.Type().Bits())
		if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || math.Trunc(f) >= maxExcl {
			return &mapstructure.ParseError{
				Expected: dst,
				Value:    src.Interface(),
				Err:      fmt.Errorf("%g overflows %s", f, dst.Type()),
			}
		}
	case reflect.String:
		if jn, ok := reflect.TypeAssert[json.Number](src); ok {
			if u, err := strconv.ParseUint(string(jn), 0, 64); err == nil && dst.OverflowUint(u) {
				return &mapstructure.ParseError{
					Expected: dst,
					Value:    src.Interface(),
					Err:      fmt.Errorf("%d overflows %s", u, dst.Type()),
				}
			}
		}
	}
	return nil
}
