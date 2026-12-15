package gen

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
)

func validateNames(r wire.Rule) error {
	if r.Items != nil {
		return validateNames(*r.Items)
	}
	seen := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(r.Fields)) {
		if !fieldName.MatchString(key) {
			return fmt.Errorf("非法嵌套字段 %q", key)
		}
		name := OperationField(key)
		if seen[name] {
			return fmt.Errorf("非法或重复的嵌套字段 %q", key)
		}
		seen[name] = true
		if err := validateNames(r.Fields[key]); err != nil {
			return err
		}
	}
	return nil
}

func (o Operation) FieldType(field string) string { return goShape(o.Rules[field]) }
func (o Operation) Complex(field string) bool     { return o.Rules[field].Composite() }

// CopyInput emits a detached copy for a pre-write hook. Assignment alone aliases
// optional strings, optional objects, and array backing storage, including nested
// elements. Keep the generated code typed and preserve missing versus empty.
func (o Operation) CopyInput(name string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s:=in\n", name)
	for _, key := range slices.Sorted(maps.Keys(o.Input)) {
		copyShape(&b, name+"."+OperationField(key), o.Rules[key], 0)
	}
	return b.String()
}

func copyShape(b *strings.Builder, path string, r wire.Rule, depth int) {
	if r.StringMapBytes != 0 {
		fmt.Fprintf(b, "if %[1]s!=nil{cloned:=make(map[string]string,len(%[1]s));for k,v:=range %[1]s{cloned[k]=v};%[1]s=cloned}\n", path)
		return
	}
	if r.Items != nil {
		fmt.Fprintf(b, "%[1]s=append(%[1]s[:0:0],%[1]s...)\n", path)
		var nested strings.Builder
		index := fmt.Sprintf("i%d", depth)
		copyShape(&nested, path+"["+index+"]", *r.Items, depth+1)
		if nested.Len() > 0 {
			fmt.Fprintf(b, "for %s:=range %s{\n%s}\n", index, path, nested.String())
		}
		return
	}
	if r.Optional {
		fmt.Fprintf(b, "if %[1]s!=nil{value:=*%[1]s;%[1]s=&value\n", path)
		defer b.WriteString("}\n")
	}
	for _, k := range slices.Sorted(maps.Keys(r.Fields)) {
		copyShape(b, path+"."+OperationField(k), r.Fields[k], depth)
	}
}

func hasOptional(r wire.Rule) bool {
	if r.Optional || r.Items != nil && hasOptional(*r.Items) {
		return true
	}
	for _, child := range r.Fields {
		if hasOptional(child) {
			return true
		}
	}
	return false
}

func jsonField(key string, r *wire.Rule) string {
	if r != nil && r.Optional {
		if r.Items != nil || r.StringMapBytes != 0 {
			return key + ",omitzero"
		}
		return key + ",omitempty"
	}
	return key
}

func goShape(r wire.Rule) string {
	if r.StringMapBytes != 0 {
		return "map[string]string"
	}
	if r.Optional && r.Items == nil {
		r.Optional = false
		return "*" + goShape(r)
	}
	if r.Items != nil {
		return "[]" + goShape(*r.Items)
	}
	if r.Fields == nil {
		return "string"
	}
	var b strings.Builder
	b.WriteString("struct{")
	for _, key := range slices.Sorted(maps.Keys(r.Fields)) {
		child := r.Fields[key]
		fmt.Fprintf(&b, "%s %s %q;", OperationField(key), goShape(child), "json:\""+jsonField(key, &child)+"\"")
	}
	b.WriteString("}")
	return b.String()
}

func ruleSource(r wire.Rule) string {
	if !r.Composite() || r.StringMapBytes != 0 {
		var b strings.Builder
		b.WriteString("wire.Rule{")
		value := reflect.ValueOf(r)
		for i := 0; i < value.NumField(); i++ {
			field := value.Field(i)
			if !field.IsZero() {
				fmt.Fprintf(&b, "%s:%#v,", value.Type().Field(i).Name, field.Interface())
			}
		}
		b.WriteString("}")
		return b.String()
	}
	if r.Items != nil {
		extra := ""
		if r.Optional {
			extra = ",Optional:true"
		}
		return fmt.Sprintf("wire.Rule{Items:&%s,MinItems:%d,MaxItems:%d,Sensitive:%t%s}", ruleSource(*r.Items), r.MinItems, r.MaxItems, r.Sensitive, extra)
	}
	var b strings.Builder
	b.WriteString("wire.Rule{")
	if r.Optional {
		b.WriteString("Optional:true,")
	}
	fmt.Fprintf(&b, "Sensitive:%t,Fields:map[string]wire.Rule{", r.Sensitive)
	for _, k := range slices.Sorted(maps.Keys(r.Fields)) {
		fmt.Fprintf(&b, "%q:%s,", k, ruleSource(r.Fields[k]))
	}
	b.WriteString("}}")
	return b.String()
}

func fieldRules(fields []fieldDef) string {
	var b strings.Builder
	b.WriteString("map[string]wire.Rule{")
	for _, f := range fields {
		fmt.Fprintf(&b, "%q:%s,", f.Name, f.literal())
	}
	b.WriteString("}")
	return b.String()
}

func bindFields(b *strings.Builder, fields []fieldDef, target, onError string) {
	for _, f := range fields {
		if f.rule.Optional && f.rule.Composite() {
			fmt.Fprintf(b, "if value,ok:=fields[%q];ok{if err:=wire.Bind(value,&%s.%s);err!=nil{%s}}\n", f.Name, target, camel(f.Name), onError)
		} else if f.rule.Optional {
			fmt.Fprintf(b, "if value,ok:=fields[%q];ok{%s.%s=&value}\n", f.Name, target, camel(f.Name))
		} else if f.rule.Composite() {
			fmt.Fprintf(b, "if err:=wire.Bind(fields[%q],&%s.%s);err!=nil{%s}\n", f.Name, target, camel(f.Name), onError)
		} else {
			fmt.Fprintf(b, "%s.%s=fields[%q]\n", target, camel(f.Name), f.Name)
		}
	}
}
