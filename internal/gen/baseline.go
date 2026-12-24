package gen

import (
	"fmt"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	yaml "go.yaml.in/yaml/v3"
)

func decodeLegacy(path string, data []byte, out any) (*yaml.Node, error) {
	var tree yaml.Node
	if err := yaml.Unmarshal(data, &tree); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(tree.Content) != 1 || tree.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: expected a mapping", path)
	}
	var walk func(*yaml.Node) error
	walk = func(n *yaml.Node) error {
		if n.Anchor != "" || n.Kind == yaml.AliasNode || n.Tag == "!!merge" || n.Tag == "!!null" || n.Style&yaml.TaggedStyle != 0 {
			return fmt.Errorf("%s:%d:%d: aliases, tags and null are not supported", path, n.Line, n.Column)
		}
		for i, c := range n.Content {
			if n.Kind == yaml.MappingNode && i%2 == 0 && c.Tag != "!!str" {
				return fmt.Errorf("%s:%d:%d: expected a string key", path, c.Line, c.Column)
			}
			if err := walk(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(&tree); err != nil {
		return nil, err
	}
	if err := manifest.Strict(data, out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// The line-number decoders on eventDef, fieldDef and codeDef use
	// Node.Decode, which does not inherit Decoder.KnownFields.
	root := tree.Content[0]
	for i := 0; i < len(root.Content); i += 2 {
		for _, item := range root.Content[i+1].Content {
			switch root.Content[i].Value {
			case "errors":
				if err := checkMappingKeys(path, *item, "error", "code", "status", "message"); err != nil {
					return nil, err
				}
			case "events":
				if err := checkMappingKeys(path, *item, "event", "name", "topic", "fields"); err != nil {
					return nil, err
				}
				for j := 0; j+1 < len(item.Content); j += 2 {
					if item.Content[j].Value == "fields" {
						for _, field := range item.Content[j+1].Content {
							if err := checkMappingKeys(path, *field, "field", "name", "type", "required", "omit"); err != nil {
								return nil, err
							}
						}
					}
				}
			}
		}
	}
	return &tree, nil
}

// DSLInput selects the declarations accepted by a reader. Only the old side
// of a comparison accepts earlier formats. Neither decoder returns source text.
type DSLInput uint8

const (
	CurrentDSL DSLInput = iota
	HistoricalBaseline
)

func (syntax DSLInput) read(path string, data []byte) (sourceFile, error) {
	f, err := parseSource(path, data)
	if err == nil || syntax != HistoricalBaseline {
		return f, err
	}
	if old, e := parseDSL(path, data, true); e == nil {
		return old, nil
	}
	// Historical YAML has no locations on its decoded type or operation maps.
	// Record the original positions directly, without printing a replacement.
	f = sourceFile{locations: map[string]string{}}
	var dst any = &f.domainSource
	host := strings.HasPrefix(path, "http/")
	if host {
		dst = &f.http
	}
	tree, err := decodeLegacy(path, data, dst)
	if err != nil {
		return sourceFile{}, err
	}
	if host && f.http.Version != 1 || !host && f.Version != 1 {
		return sourceFile{}, fmt.Errorf("%s: expected version 1", path)
	}
	root := tree.Content[0]
	for i := 0; i < len(root.Content); i += 2 {
		section := root.Content[i].Value
		entries := root.Content[i+1].Content
		switch section {
		case "operations", "types", "permissions":
			for j := 0; j < len(entries); j += 2 {
				n := entries[j]
				f.locations[section+"."+n.Value] = fmt.Sprintf("%s:%d:%d", path, n.Line, n.Column)
			}
		case "routes":
			for j, n := range entries {
				f.http.Routes[j].Location = fmt.Sprintf("%s:%d:%d", path, n.Line, n.Column)
			}
		}
	}
	return f, nil
}
