package errs

import "reflect"

func cloneParams(params map[string]any) map[string]any {
	if len(params) == 0 {
		return nil
	}
	seen := make(map[paramRef]reflect.Value)
	return cloneParam(reflect.ValueOf(params), seen).Interface().(map[string]any)
}

type paramRef struct {
	typ reflect.Type
	ptr uintptr
	len int
}

func cloneParam(v reflect.Value, seen map[paramRef]reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if !v.IsNil() {
			return cloneParam(v.Elem(), seen)
		}
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := range v.NumField() {
			if out.Field(i).CanSet() {
				out.Field(i).Set(cloneParam(v.Field(i), seen))
			}
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(cloneParam(v.Index(i), seen))
		}
		return out
	case reflect.Map, reflect.Slice, reflect.Pointer:
		if v.IsNil() {
			return v
		}
		ref := paramRef{typ: v.Type(), ptr: v.Pointer()}
		if v.Kind() == reflect.Slice {
			ref.len = v.Len()
		}
		if prev, ok := seen[ref]; ok {
			return prev
		}
		switch v.Kind() {
		case reflect.Map:
			out := reflect.MakeMapWithSize(v.Type(), v.Len())
			seen[ref] = out
			iter := v.MapRange()
			for iter.Next() {
				out.SetMapIndex(iter.Key(), cloneParam(iter.Value(), seen))
			}
			return out
		case reflect.Slice:
			out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			seen[ref] = out
			for i := range v.Len() {
				out.Index(i).Set(cloneParam(v.Index(i), seen))
			}
			return out
		case reflect.Pointer:
			out := reflect.New(v.Type().Elem()).Convert(v.Type())
			seen[ref] = out
			out.Elem().Set(cloneParam(v.Elem(), seen))
			return out
		}
	}
	return v
}
