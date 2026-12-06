package config

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/maps"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

const keyDelim = "."

// Validator 校验完成解码的顶层配置。嵌套配置由顶层 Validate 显式校验。
type Validator interface {
	Validate() error
}

// Option 向单次 [Load] 添加一个配置层。
type Option func(*koanf.Koanf) error

// WithFile 从 path 加载一个 YAML 配置层。空路径会跳过该层。
func WithFile(path string) Option {
	return func(k *koanf.Koanf) error {
		if path == "" {
			return nil
		}
		if err := k.Load(file.Provider(path), yaml.Parser()); err != nil {
			return fmt.Errorf("YAML file %q: %w", path, err)
		}
		return nil
	}
}

// WithEnv 加载具有指定前缀的环境变量。前缀以一个下划线与键名分隔。
// 键名转为小写，双下划线分隔嵌套层级，单下划线保留。前缀必须包含空白和下划线以外的字符。
func WithEnv(prefix string) Option {
	prefix = strings.TrimRightFunc(strings.TrimSpace(prefix), func(r rune) bool {
		return r == '_' || unicode.IsSpace(r)
	})
	return func(k *koanf.Koanf) error {
		if prefix == "" {
			return errors.New("environment: prefix must not be empty")
		}
		envPrefix := prefix + "_"
		return k.Load(env.Provider(keyDelim, env.Opt{
			Prefix: envPrefix,
			TransformFunc: func(key, value string) (string, any) {
				key = strings.TrimPrefix(key, envPrefix)
				return strings.ToLower(strings.ReplaceAll(key, "__", keyDelim)), value
			},
		}), nil)
	}
}

// WithOverrides 加载支持点分键名与嵌套映射的配置层。空映射会跳过该层。
func WithOverrides(overrides map[string]any) Option {
	return func(k *koanf.Koanf) error {
		if len(overrides) == 0 {
			return nil
		}
		return k.Load(confmap.Provider(overrides, keyDelim), nil)
	}
}

// WithProvider 使用 Koanf Provider 和 Parser 加载一个配置层。
// p 必须非 nil。pa 为 nil 时直接读取 Provider 提供的映射。
// 并发复用该配置层时，Provider 和 Parser 必须支持并发读取。返回的只读映射可以共享。
func WithProvider(p koanf.Provider, pa koanf.Parser) Option {
	if pa != nil {
		pa = copyingParser{pa}
	}
	return func(k *koanf.Koanf) error {
		value := reflect.ValueOf(p)
		switch value.Kind() {
		case reflect.Invalid:
			return errors.New("provider: nil provider")
		case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
			if value.IsNil() {
				return errors.New("provider: nil provider")
			}
		}
		if err := k.Load(copyingProvider{p}, pa); err != nil {
			return fmt.Errorf("provider %T: %w", p, err)
		}
		return nil
	}
}

type copyingProvider struct{ koanf.Provider }

// Read 返回 Provider 映射的独立副本。
func (p copyingProvider) Read() (map[string]any, error) {
	return copyInputMap(p.Provider.Read())
}

type copyingParser struct{ koanf.Parser }

// Unmarshal 返回 Parser 解码结果的独立副本。
func (p copyingParser) Unmarshal(data []byte) (map[string]any, error) {
	return copyInputMap(p.Parser.Unmarshal(data))
}

func copyInputMap(data map[string]any, err error) (map[string]any, error) {
	if err != nil {
		return nil, err
	}
	return maps.Copy(data), nil
}

// Load 将各配置层按传入顺序合并到预填默认值的非 nil 结构体指针 dst。
// 每次调用独立加载；遇到未知键会报错。解码成功后，若 dst 实现 [Validator]，则调用一次 Validate。
func Load(dst any, opts ...Option) error {
	target := reflect.ValueOf(dst)
	if target.Kind() != reflect.Pointer || target.IsNil() || target.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("config: dst must be a non-nil pointer to a struct, got %T", dst)
	}

	k := koanf.New(keyDelim)
	for _, opt := range opts {
		if opt != nil {
			if err := opt(k); err != nil {
				return fmt.Errorf("config: load: %w", err)
			}
		}
	}
	if err := k.UnmarshalWithConf("", dst, koanf.UnmarshalConf{
		DecoderConfig: &mapstructure.DecoderConfig{
			TagName:          "koanf",
			ErrorUnused:      true,
			WeaklyTypedInput: true,
			DecodeHook: mapstructure.ComposeDecodeHookFunc(
				mapstructure.StringToTimeDurationHookFunc(),
				mapstructure.StringToSliceHookFunc(","),
				mapstructure.TextUnmarshallerHookFunc(),
			),
		},
	}); err != nil {
		return fmt.Errorf("config: decode: %w", err)
	}
	if v, ok := dst.(Validator); ok {
		if err := v.Validate(); err != nil {
			return fmt.Errorf("config: validate: %w", err)
		}
	}
	return nil
}
