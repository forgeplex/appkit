package gen

import "strings"

// Both event generators use renderStruct's regular DTOs, not the private
// unary request views. Resolve each DTO once and never expand another named
// DTO inside it (checkTypes limits event DTOs to a single named layer).
func eventItemFields(types []typeDef) map[string][]EventField {
	named := make(map[string][]EventField, len(types))
	for _, t := range types {
		if t.Alias != "" || len(t.Fields) == 0 {
			continue
		}
		for _, f := range t.Fields {
			field := eventWireField(f, nil, 2) // event -> array item -> field
			// encoding/json's omitempty never removes value structs.
			if f.Type == "timestamp" || f.Type == "refs" {
				field.Omit = ""
			}
			field.Required = field.Omit == ""
			named[t.Name] = append(named[t.Name], field)
		}
	}
	return named
}

// Keep the schema spelling for diagnostics, including V2 DTOs where only
// Go names acquire a suffix. Describe JSON shape, not runtime values.
func eventWireField(f fieldDef, named map[string][]EventField, depth int) EventField {
	field := EventField{Name: f.Name, Type: f.Type, Omit: f.Omit, Required: f.Required, WireType: "unknown"}
	if depth > 6 || f.rule != nil { // wire.Rule's maximum input nesting
		return field
	}
	if item, ok := strings.CutPrefix(f.Type, "[]"); ok {
		element := eventWireField(fieldDef{Type: item, Required: true}, named, depth+1)
		field.WireType, field.Items = "array", &element
		return field
	}
	typ := f.Type
	if scalar, ok := goTypes[typ]; ok {
		typ = scalar
	}
	switch typ {
	case "string", "time.Time", "*timestamp":
		field.WireType = "string"
	case "int", "int64":
		field.WireType = "number"
	case "bool":
		field.WireType = "bool"
	case "map[string]string", "refs":
		field.WireType = "map[string]string"
	default:
		if fields, ok := named[f.Type]; ok {
			field.WireType, field.Fields = "object", fields
		}
	}
	return field
}
