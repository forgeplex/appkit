package gen

import (
	"fmt"
	"maps"
	"slices"

	"github.com/forgeplex/appkit/contract/wire"
)

// EventField summarizes the validated field declaration. Constraints marks
// additional decoder checks that cannot be inferred from a producer's type.
type EventField struct {
	Name        string       `json:"name"`
	Type        string       `json:"type"`
	WireType    string       `json:"wireType,omitempty"`
	Items       *EventField  `json:"items,omitempty"`
	Fields      []EventField `json:"fields,omitempty"`
	Omit        string       `json:"omit,omitempty"`
	Required    bool         `json:"required"`
	Enum        []string     `json:"enum,omitempty"`
	Constraints bool         `json:"constraints,omitempty"`
}

// EventDeclaration comes from the same validated input as the generated Go
// package. Format is the declaration format, not a Go module version.
type EventDeclaration struct {
	Package, Name, Topic, Source string
	Format                       int
	Fields                       []EventField
}

func eventDeclarations(pkg, source string, version int, events []eventDef, types []typeDef) []EventDeclaration {
	if len(events) == 0 {
		return nil
	}
	named := eventItemFields(types)
	var result []EventDeclaration
	for _, ev := range events {
		file := source
		if ev.file != "" {
			file = ev.file
		}
		d := EventDeclaration{Package: pkg, Name: ev.Name, Topic: ev.Topic,
			Source: fmt.Sprintf("%s:%d", file, ev.line), Format: version, Fields: make([]EventField, 0, len(ev.Fields))}
		for _, f := range ev.Fields {
			d.Fields = append(d.Fields, eventWireField(f, named, 0))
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
		result = append(result, inboxEventField(name, o.Rules[name]))
	}
	return result
}

func inboxEventField(name string, r wire.Rule) EventField {
	f := EventField{Name: name, Type: "string", Required: !r.Optional, Enum: slices.Clone(r.Enum),
		Constraints: r.Format != "" || r.Cursor || r.DistinctFrom != "" || r.MinLength != 0 || r.MaxLength != 0 || r.Min != "" || r.Max != ""}
	switch {
	case r.Items != nil:
		f.Type = "array"
		item := inboxEventField("", *r.Items)
		f.Items = &item
	case r.Fields != nil:
		f.Type = "object"
		for _, key := range slices.Sorted(maps.Keys(r.Fields)) {
			f.Fields = append(f.Fields, inboxEventField(key, r.Fields[key]))
		}
	case r.StringMapBytes != 0:
		f.Type = "map[string]string"
	}
	f.WireType = f.Type
	return f
}
