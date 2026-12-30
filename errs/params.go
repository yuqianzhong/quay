package errs

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
)

func cloneParams(params map[string]any) map[string]any {
	if len(params) == 0 {
		return nil
	}
	out := make(map[string]any, len(params))
	for key, value := range params {
		if value == nil {
			out[key] = nil
			continue
		}
		c := paramCloner{seen: make(map[paramRef]reflect.Value)}
		copied := c.clone(reflect.ValueOf(value))
		if c.useJSON {
			data, err := json.Marshal(value)
			if err != nil {
				return nil
			}
			out[key] = jsontext.Value(data)
		} else {
			out[key] = copied.Interface()
		}
	}
	return out
}

type paramRef struct {
	typ reflect.Type
	ptr uintptr
	len int
}

type paramCloner struct {
	seen    map[paramRef]reflect.Value
	useJSON bool
}

func (c *paramCloner) clone(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		return c.clone(v.Elem())
	case reflect.Map, reflect.Slice, reflect.Pointer:
		if v.IsNil() {
			return v
		}
		ref := paramRef{typ: v.Type(), ptr: v.Pointer()}
		if v.Kind() == reflect.Slice {
			ref.len = v.Len()
		}
		if prev, ok := c.seen[ref]; ok {
			if !prev.IsValid() {
				c.useJSON = true
				return reflect.Zero(v.Type())
			}
			return prev
		}
		c.seen[ref] = reflect.Value{}
		out := c.copyValue(v)
		c.seen[ref] = out
		return out
	}
	return c.copyValue(v)
}

func (c *paramCloner) copyValue(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Map:
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(c.clone(iter.Key()), c.clone(iter.Value()))
		}
		return out
	case reflect.Array, reflect.Slice:
		var out reflect.Value
		if v.Kind() == reflect.Array {
			out = reflect.New(v.Type()).Elem()
		} else {
			out = reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		}
		for i := range v.Len() {
			out.Index(i).Set(c.clone(v.Index(i)))
		}
		return out
	case reflect.Pointer:
		out := reflect.New(v.Type().Elem()).Convert(v.Type())
		out.Elem().Set(c.clone(v.Elem()))
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		for i := range v.NumField() {
			if !out.Field(i).CanSet() {
				return c.cloneOpaque(v)
			}
			out.Field(i).Set(c.clone(v.Field(i)))
		}
		return out
	default:
		return v
	}
}

// cloneOpaque 通过 JSON 复制带私有字段的结构体。无法无损还原时保留整个参数的 JSON 表示。
func (c *paramCloner) cloneOpaque(v reflect.Value) reflect.Value {
	data, err := json.Marshal(v.Interface())
	out := reflect.New(v.Type())
	if err != nil || json.Unmarshal(data, out.Interface()) != nil || !reflect.DeepEqual(v.Interface(), out.Elem().Interface()) {
		c.useJSON = true
	}
	return out.Elem()
}
