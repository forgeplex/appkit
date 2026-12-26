package wire

import (
	"encoding/json"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/forgeplex/appkit/apperr"
)

// ParseTagRule builds a wire rule for a Go field. Unspecified collection and
// byte limits use the largest bounds supported by Rule.Check.
func ParseTagRule(ft reflect.Type, jsonTag, validateTag, sensitiveTag string) (Rule, error) {
	return parseTagRule(ft, jsonTag, validateTag, sensitiveTag, 0)
}

// Convert bridges structurally equivalent wire DTOs whose struct tags differ
// (e.g. gen/dto types with validate tags and contract/api types with json-only tags).
func Convert[T any](v any) (T, error) {
	var out T
	raw, err := json.Marshal(v)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}

// ValidatePageBounds validates paginated list/report item counts against the requested limit.
func ValidatePageBounds(limitRaw string, itemCount int, reportTotalRaw string, isReport bool) error {
	limit, _ := strconv.Atoi(limitRaw)
	if isReport {
		total, err := strconv.ParseInt(reportTotalRaw, 10, 64)
		if err != nil || total < int64(itemCount) {
			return apperr.New("INVALID_OUTPUT", 500, "报表总数无效")
		}
	}
	if itemCount > limit {
		return apperr.New("INVALID_OUTPUT", 500, "分页结果超过请求上限")
	}
	return nil
}

// Clone returns a deep copy of a wire DTO so authorization hooks cannot mutate caller input.
func Clone[T any](v T) T {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return v
	}
	return cloneValue(rv).Interface().(T)
}

func cloneValue(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		cp := reflect.New(v.Type().Elem())
		cp.Elem().Set(cloneValue(v.Elem()))
		return cp
	case reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		cp := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			cp.Index(i).Set(cloneValue(v.Index(i)))
		}
		return cp
	case reflect.Map:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		cp := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			cp.SetMapIndex(iter.Key(), cloneValue(iter.Value()))
		}
		return cp
	case reflect.Struct:
		cp := reflect.New(v.Type()).Elem()
		for i := 0; i < v.NumField(); i++ {
			if cp.Field(i).CanSet() {
				cp.Field(i).Set(cloneValue(v.Field(i)))
			}
		}
		return cp
	default:
		return v
	}
}

func parseTagRule(t reflect.Type, jsonTag, validateTag, sensitiveTag string, depth int) (Rule, error) {
	// Allow the root DTO plus the six nested levels supported by Rule.Check.
	if t == nil || depth > 7 {
		return Rule{}, malformed("")
	}
	r := Rule{Sensitive: sensitiveTag == "true"}
	if t.Kind() == reflect.Pointer {
		r.Optional = true
		t = t.Elem()
	}
	_, opts, _ := strings.Cut(jsonTag, ",")
	for _, opt := range strings.Split(opts, ",") {
		if opt == "omitempty" || opt == "omitzero" {
			r.Optional = true
		}
	}
	switch {
	case t == reflect.TypeFor[json.RawMessage]():
		r.Type = "raw"
		r.RawBytes = 65536
	case t == reflect.TypeFor[map[string]string]():
		r.StringMapBytes = 65536
	case t.Kind() == reflect.Slice:
		item, err := parseTagRule(t.Elem(), "", "", "", depth+1)
		if err != nil {
			return Rule{}, err
		}
		r.Items = &item
		r.MaxItems = 1000
	case t.Kind() == reflect.Struct:
		r.Fields = make(map[string]Rule)
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag := f.Tag.Get("json")
			name, _, _ := strings.Cut(tag, ",")
			if !f.IsExported() || name == "-" {
				continue
			}
			if name == "" {
				name = f.Name
			}
			if _, dup := r.Fields[name]; dup {
				return Rule{}, malformed(name)
			}
			child, err := parseTagRule(f.Type, tag, f.Tag.Get("validate"), f.Tag.Get("sensitive"), depth+1)
			if err != nil {
				return Rule{}, malformed(name)
			}
			child.GoName = f.Name
			r.Fields[name] = child
		}
	default:
		switch t.Kind() {
		case reflect.String, reflect.Bool, reflect.Int, reflect.Int64, reflect.Float64:
			r.Type = t.Kind().String()
		default:
			return Rule{}, malformed("")
		}
	}
	if validateTag == "" {
		return r, nil
	}
	target := &r
	seen := map[string]bool{}
	for _, token := range strings.Split(validateTag, ",") {
		key, val, has := strings.Cut(token, "=")
		if seen[key] || key == "" || has && val == "" {
			return Rule{}, malformed("")
		}
		seen[key] = true
		if !has {
			switch key {
			case "required":
				target.Optional = false
			case "omitempty":
				target.Optional = true
			case "allow_empty":
				target.AllowEmpty = true
			case "nullable":
				target.Nullable = true
			case "uuid", "integer", "decimal", "utc", "tenant_key":
				if target.Format != "" {
					return Rule{}, malformed("")
				}
				target.Format = key
			case "dive":
				if target.Items == nil {
					return Rule{}, malformed("")
				}
				target = target.Items
				clear(seen)
			default:
				return Rule{}, malformed("")
			}
			continue
		}
		switch key {
		case "min":
			target.Min = val
		case "max":
			target.Max = val
		case "distinct_from":
			target.DistinctFrom = val
		case "enum", "oneof":
			if key == "enum" && strings.HasPrefix(val, "%5B") {
				decoded, err := url.QueryUnescape(val)
				if err != nil || json.Unmarshal([]byte(decoded), &target.Enum) != nil {
					return Rule{}, malformed("")
				}
			} else {
				target.Enum = strings.Fields(val)
			}
			if len(target.Enum) == 0 {
				return Rule{}, malformed("")
			}
		default:
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return Rule{}, malformed("")
			}
			switch key {
			case "min_length":
				target.MinLength = n
			case "max_length":
				target.MaxLength = n
			case "precision":
				target.Precision = n
			case "scale":
				target.Scale = n
			case "min_items":
				target.MinItems = n
			case "max_items":
				target.MaxItems = n
			case "max_bytes":
				switch {
				case n == 0:
					return Rule{}, malformed("")
				case target.IsRaw():
					target.RawBytes = n
				case target.StringMapBytes != 0:
					target.StringMapBytes = n
				default:
					return Rule{}, malformed("")
				}
			default:
				return Rule{}, malformed("")
			}
		}
	}
	if r.Check() != nil {
		return Rule{}, malformed("")
	}
	return r, nil
}

var structRules sync.Map // reflect.Type -> func() (Rule, error)

// ValidateStruct checks exported JSON fields on a struct or pointer to one.
func ValidateStruct(v any) error {
	value := reflect.Indirect(reflect.ValueOf(v))
	if value.Kind() != reflect.Struct {
		return malformed("")
	}
	t := value.Type()
	compiled, ok := structRules.Load(t)
	if !ok {
		compiled, _ = structRules.LoadOrStore(t, sync.OnceValues(func() (Rule, error) {
			return ParseTagRule(t, "", "", "")
		}))
	}
	rule, err := compiled.(func() (Rule, error))()
	if err != nil {
		return err
	}
	return rule.validateTagged("", value)
}

// Walk objects separately because generated shapes assume every field has
// an explicit JSON name and no fields are excluded.
func (r Rule) validateTagged(path string, v reflect.Value) error {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			if r.Optional {
				return nil
			}
			return malformed(path)
		}
		v = v.Elem()
	} else if r.Optional && !r.Composite() && !r.IsRaw() && v.IsZero() {
		return nil
	}
	if r.Fields != nil {
		for _, key := range slices.Sorted(maps.Keys(r.Fields)) {
			field := r.Fields[key]
			name := key
			if path != "" {
				name = path + "." + key
			}
			x := v.FieldByName(field.GoName)
			if err := field.validateTagged(name, x); err != nil {
				return err
			}
			if field.DistinctFrom != "" {
				other, ok := r.Fields[field.DistinctFrom]
				if !ok || other.Type != "string" {
					return malformed(name)
				}
				xv := reflect.Indirect(x)
				yv := reflect.Indirect(v.FieldByName(other.GoName))
				if xv.IsValid() && yv.IsValid() {
					if err := Distinct(name, xv.String(), yv.String()); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if r.Items != nil && r.Items.Composite() {
		if v.IsNil() && r.Optional {
			return nil
		}
		if v.IsNil() || v.Len() < r.MinItems || v.Len() > r.MaxItems {
			return malformed(path)
		}
		for i := 0; i < v.Len(); i++ {
			if err := r.Items.validateTagged(path+"["+strconv.Itoa(i)+"]", v.Index(i)); err != nil {
				return err
			}
		}
		return nil
	}
	if !r.IsRaw() && !r.Composite() {
		r.Optional = false
	}
	return r.Validate(path, v.Interface())
}

// ValidateOutput hides contract details from callers on output failures.
func ValidateOutput(v any) error {
	if ValidateStruct(v) != nil {
		return apperr.New("INVALID_OUTPUT", 500, "操作输出不符合契约")
	}
	return nil
}
