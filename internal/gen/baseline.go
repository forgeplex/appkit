package gen

// DSLInput selects the declarations accepted by a reader.
// Only syntax = "v2" .appkit declarations are supported.
type DSLInput uint8

const (
	CurrentDSL DSLInput = iota
)

func (syntax DSLInput) read(path string, data []byte) (sourceFile, error) {
	return parseSource(path, data)
}
