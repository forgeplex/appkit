package gen

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
)

func goFieldName(key string, r wire.Rule) string {
	if r.GoName != "" {
		return r.GoName
	}
	return OperationField(key)
}

func validateNames(r wire.Rule) error {
	if r.Items != nil {
		return validateNames(*r.Items)
	}
	seen := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(r.Fields)) {
		if !jsonFieldKey.MatchString(key) {
			return fmt.Errorf("非法嵌套字段 %q", key)
		}
		child := r.Fields[key]
		name := goFieldName(key, child)
		if seen[name] {
			return fmt.Errorf("非法或重复的嵌套字段 %q", key)
		}
		seen[name] = true
		if err := validateNames(child); err != nil {
			return err
		}
	}
	return nil
}

func (o Operation) FieldName(field string) string { return goFieldName(field, o.Rules[field]) }
func (o Operation) DTOField(key string) string {
	return writeMember(key, o.Rules[key], "", fieldDoc{})
}
func (o Operation) CompositeInput() bool {
	for k := range o.Input {
		if o.Rules[k].Composite() {
			return true
		}
	}
	return false
}
func (o Operation) CompositeOutput() bool {
	for _, k := range o.Output {
		if o.Rules[k].Composite() {
			return true
		}
	}
	return false
}
func (o Operation) FieldType(field string) string { return goShape(o.Rules[field]) }
func (o Operation) Complex(field string) bool {
	r := o.Rules[field]
	return r.Composite() || r.IsTypedScalar() || r.IsRaw()
}
func (o Operation) DerefOptional(field string) bool {
	r := o.Rules[field]
	return r.Optional && r.Items == nil && r.StringMapBytes == 0 && !r.IsRaw()
}
func (o Operation) RawInput() bool {
	for k := range o.Input {
		if ruleUsesRawJSON(o.Rules[k]) {
			return true
		}
	}
	return false
}
func (o Operation) UsesRawJSON() bool {
	for _, r := range o.Rules {
		if ruleUsesRawJSON(r) {
			return true
		}
	}
	return false
}

func ruleUsesRawJSON(r wire.Rule) bool {
	if r.IsRaw() {
		return true
	}
	if r.Items != nil {
		return ruleUsesRawJSON(*r.Items)
	}
	for _, child := range r.Fields {
		if ruleUsesRawJSON(child) {
			return true
		}
	}
	return false
}

// CopyInput emits a detached copy for a pre-write hook. Assignment alone aliases
// optional pointers, slices, maps, and raw JSON storage, including nested elements.
// Keep the generated code typed and preserve missing versus empty.
func (o Operation) CopyInput(name string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s:=in\n", name)
	for _, key := range slices.Sorted(maps.Keys(o.Input)) {
		copyShape(&b, name+"."+o.FieldName(key), o.Rules[key], 0)
	}
	return b.String()
}

func copyShape(b *strings.Builder, path string, r wire.Rule, depth int) {
	if r.StringMapBytes != 0 {
		fmt.Fprintf(b, "if %[1]s!=nil{cloned:=make(map[string]string,len(%[1]s));for k,v:=range %[1]s{cloned[k]=v};%[1]s=cloned}\n", path)
		return
	}
	if r.IsRaw() {
		fmt.Fprintf(b, "if %[1]s!=nil{%[1]s=append(json.RawMessage(nil),%[1]s...)}\n", path)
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
		copyShape(b, path+"."+goFieldName(k, r.Fields[k]), r.Fields[k], depth)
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
		if r.Items != nil || r.StringMapBytes != 0 || r.IsRaw() {
			return key + ",omitzero"
		}
		return key + ",omitempty"
	}
	return key
}

func goShape(r wire.Rule) string {
	return renderGoShape(r, false)
}

func shapeStructTag(key string, r wire.Rule) string {
	tags := fmt.Sprintf("json:%q", jsonField(key, &r))
	_, attrs := goRule(r, "", fieldDoc{})
	if len(attrs) > 0 {
		tags += fmt.Sprintf(" validate:%q", strings.Join(attrs, ","))
	}
	if r.Sensitive {
		tags += ` sensitive:"true"`
	}
	return tags
}

func goShapeNamedStruct(fields map[string]wire.Rule) string {
	var b strings.Builder
	b.WriteString("struct{")
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		child := fields[key]
		fmt.Fprintf(&b, "%s %s `%s`;", goFieldName(key, child), renderGoShape(child, true), shapeStructTag(key, child))
	}
	b.WriteString("}")
	return b.String()
}

func renderGoShape(r wire.Rule, named bool) string {
	if r.StringMapBytes != 0 {
		return "map[string]string"
	}
	if r.IsRaw() {
		return "json.RawMessage"
	}
	if r.Optional && r.Items == nil {
		r.Optional = false
		return "*" + renderGoShape(r, named)
	}
	if r.Items != nil {
		return "[]" + renderGoShape(*r.Items, named)
	}
	if r.Fields == nil {
		return r.ScalarType()
	}
	if named && r.TypeName != "" {
		return r.TypeName
	}
	var b strings.Builder
	b.WriteString("struct{")
	for _, key := range slices.Sorted(maps.Keys(r.Fields)) {
		child := r.Fields[key]
		tag := fmt.Sprintf("json:%q", jsonField(key, &child))
		if named {
			tag = shapeStructTag(key, child)
		}
		fmt.Fprintf(&b, "%s %s `%s`;", goFieldName(key, child), renderGoShape(child, named), tag)
	}
	b.WriteString("}")
	return b.String()
}

func ruleSource(r wire.Rule) string {
	r.GoName = ""
	r.TypeName = ""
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
			extra += ",Optional:true"
		}
		if r.Nullable {
			extra += ",Nullable:true"
		}
		return fmt.Sprintf("wire.Rule{Items:&%s,MinItems:%d,MaxItems:%d,Sensitive:%t%s}", ruleSource(*r.Items), r.MinItems, r.MaxItems, r.Sensitive, extra)
	}
	var b strings.Builder
	b.WriteString("wire.Rule{")
	if r.Optional {
		b.WriteString("Optional:true,")
	}
	if r.Nullable {
		b.WriteString("Nullable:true,")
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
		r := wire.Rule{}
		if f.rule != nil {
			r = *f.rule
		}
		member := goFieldName(f.Name, r)
		needsBind := r.Composite() || r.IsTypedScalar() || r.IsRaw()
		if r.Optional && needsBind {
			fmt.Fprintf(b, "if value,ok:=fields[%q];ok{if err:=wire.Bind(value,&%s.%s);err!=nil{%s}}\n", f.Name, target, member, onError)
		} else if r.Optional && r.Nullable {
			fmt.Fprintf(b, "if value,ok:=fields[%q];ok&&value!=\"null\"{%s.%s=&value}\n", f.Name, target, member)
		} else if r.Optional {
			fmt.Fprintf(b, "if value,ok:=fields[%q];ok{%s.%s=&value}\n", f.Name, target, member)
		} else if needsBind {
			fmt.Fprintf(b, "if err:=wire.Bind(fields[%q],&%s.%s);err!=nil{%s}\n", f.Name, target, member, onError)
		} else {
			fmt.Fprintf(b, "%s.%s=fields[%q]\n", target, member, f.Name)
		}
	}
}
