package wire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/forgeplex/appkit/apperr"
)

// Composite is true for a declared object or array.
func (r Rule) Composite() bool { return r.Fields != nil || r.Items != nil || r.StringMapBytes != 0 }

func malformed(path string) *apperr.Error {
	e := apperr.InvalidArgument("字段结构不符合契约")
	if path != "" {
		return e.WithDetail("field", path)
	}
	return e
}

func (r Rule) read(d *json.Decoder, path string, reply bool) (any, error) {
	if !r.Composite() {
		var s *string
		if err := d.Decode(&s); err != nil || s == nil || !ValidInput(*s) && !(r.Cursor && *s == "") {
			return nil, malformed(path)
		}
		if reply && r.validateString(path, *s) != nil {
			return nil, malformed(path)
		}
		return *s, nil
	}
	tok, err := d.Token()
	if err != nil {
		return nil, malformed(path)
	}
	if r.Items != nil {
		if tok != json.Delim('[') {
			return nil, malformed(path)
		}
		a := []any{}
		for d.More() {
			if len(a) >= r.MaxItems {
				return nil, malformed(path)
			}
			v, err := r.Items.read(d, path+"["+strconv.Itoa(len(a))+"]", reply)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		if end, e := d.Token(); e != nil || end != json.Delim(']') || len(a) < r.MinItems {
			return nil, malformed(path)
		}
		return a, nil
	}
	if tok != json.Delim('{') {
		return nil, malformed(path)
	}
	if r.StringMapBytes != 0 {
		values := make(map[string]string)
		remaining := r.StringMapBytes
		for d.More() {
			token, e := d.Token()
			name, ok := token.(string)
			if _, dup := values[name]; e != nil || !ok || dup {
				return nil, malformed(path)
			}
			var value *string
			if d.Decode(&value) != nil || value == nil || !consumePair(&remaining, name, *value) {
				return nil, malformed(path)
			}
			values[name] = *value
		}
		if end, e := d.Token(); e != nil || end != json.Delim('}') {
			return nil, malformed(path)
		}
		return values, nil
	}
	obj := map[string]any{}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		f, known := r.Fields[name]
		if err != nil || !ok || !known {
			return nil, malformed(path)
		}
		child := path + "." + name
		if _, dup := obj[name]; dup {
			return nil, malformed(child)
		}
		v, e := f.read(d, child, reply)
		if e != nil {
			return nil, e
		}
		obj[name] = v
	}
	if end, e := d.Token(); e != nil || end != json.Delim('}') {
		return nil, malformed(path)
	}
	for _, key := range slices.Sorted(maps.Keys(r.Fields)) {
		if _, ok := obj[key]; !ok && !r.Fields[key].Optional {
			return nil, malformed(path + "." + key)
		}
	}
	return obj, nil
}

// A string map is data, never a second set of field names. Keep keys out of diagnostics.
func consumePair(remaining *int, key, value string) bool {
	*remaining -= len(key) + len(value)
	return *remaining >= 0 && utf8.ValidString(key) && utf8.ValidString(value) && !strings.ContainsRune(key, 0) && !strings.ContainsRune(value, 0)
}

// Bind decodes an already checked canonical composite into a generated field.
func Bind(value string, dst any) error {
	dec := json.NewDecoder(bytes.NewBufferString(value))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apperr.Internal(fmt.Errorf("generated field binding failed"))
	}
	return nil
}

// Validate checks generated Go values, including local calls with no JSON hop.
func (r Rule) Validate(path string, value any) error {
	return r.validate(path, reflect.ValueOf(value))
}
func (r Rule) validate(path string, v reflect.Value) error {
	if r.StringMapBytes != 0 {
		if !v.IsValid() || v.Type() != reflect.TypeFor[map[string]string]() || v.IsNil() && !r.Optional {
			return malformed(path)
		}
		remaining := r.StringMapBytes
		for it := v.MapRange(); it.Next(); {
			if !consumePair(&remaining, it.Key().String(), it.Value().String()) {
				return malformed(path)
			}
		}
		return nil
	}
	if r.Optional && r.Items != nil && v.Kind() == reflect.Slice && v.IsNil() {
		return nil
	}
	if r.Optional && r.Items == nil {
		if v.Kind() != reflect.Pointer {
			return malformed(path)
		}
		if r.Fields != nil {
			if v.Type().Elem().Kind() != reflect.Struct {
				return malformed(path)
			}
		} else if v.Type() != reflect.TypeFor[*string]() {
			return malformed(path)
		}
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if r.Items != nil {
		if v.Kind() != reflect.Slice || v.IsNil() || v.Len() < r.MinItems || v.Len() > r.MaxItems {
			return malformed(path)
		}
		for i := 0; i < v.Len(); i++ {
			if err := r.Items.validate(path+"["+strconv.Itoa(i)+"]", v.Index(i)); err != nil {
				return err
			}
		}
		return nil
	}
	if r.Fields != nil {
		if v.Kind() != reflect.Struct || v.NumField() != len(r.Fields) {
			return malformed(path)
		}
		for i := 0; i < v.NumField(); i++ {
			key, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
			field, ok := r.Fields[key]
			if !ok {
				return malformed(path)
			}
			if err := field.validate(path+"."+key, v.Field(i)); err != nil {
				return err
			}
		}
		return nil
	}
	if v.Kind() != reflect.String {
		return malformed(path)
	}
	return r.validateString(path, v.String())
}
