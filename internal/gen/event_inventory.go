package gen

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
