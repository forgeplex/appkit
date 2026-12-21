package gen

import (
	"fmt"
	"maps"
	"slices"
)

// EventField summarizes the validated field declaration. Constraints marks
// additional decoder checks that cannot be inferred from a producer's type.
type EventField struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Omit        string   `json:"omit,omitempty"`
	Required    bool     `json:"required"`
	Enum        []string `json:"enum,omitempty"`
	Constraints bool     `json:"constraints,omitempty"`
}

// EventDeclaration comes from the same validated input as the generated Go
// package. Format is the declaration format, not a Go module version.
type EventDeclaration struct {
	Package, Name, Topic, Source string
	Format                       int
	Fields                       []EventField
}

func eventDeclarations(pkg, source string, version int, events []eventDef) []EventDeclaration {
	var result []EventDeclaration
	for _, ev := range events {
		file := source
		if ev.file != "" {
			file = ev.file
		}
		d := EventDeclaration{Package: pkg, Name: ev.Name, Topic: ev.Topic,
			Source: fmt.Sprintf("%s:%d", file, ev.line), Format: version, Fields: make([]EventField, 0, len(ev.Fields))}
		for _, f := range ev.Fields {
			d.Fields = append(d.Fields, EventField{Name: f.Name, Type: f.Type, Omit: f.Omit, Required: f.Required})
		}
		result = append(result, d)
	}
	return result
}

// InboxFields follows templates/inbox.tmpl. The adapter calls wire.DecodeFields
// with operation input names, not HTTP binding names. Its scalar values are
// strings, even for fields whose validation format describes a number.
func (o Operation) InboxFields() []EventField {
	result := make([]EventField, 0, len(o.Input))
	for _, name := range slices.Sorted(maps.Keys(o.Input)) {
		r := o.Rules[name]
		typ := "string"
		switch {
		case r.Items != nil:
			typ = "array"
		case r.Fields != nil:
			typ = "object"
		case r.StringMapBytes != 0:
			typ = "map[string]string"
		}
		result = append(result, EventField{Name: name, Type: typ, Required: !r.Optional, Enum: slices.Clone(r.Enum),
			Constraints: r.Composite() || r.Format != "" || r.Cursor || r.DistinctFrom != "" || r.MinLength != 0 || r.MaxLength != 0 || r.Min != "" || r.Max != ""})
	}
	return result
}
