package gen

import (
	"fmt"
	"reflect"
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

// MigrateSyntax is the only legacy reader. The result must round-trip through
// the native parser without changing a single typed declaration.
func MigrateSyntax(path string, data []byte) ([]byte, error) {
	_, nativeErr := parseSource(path, data)
	if nativeErr == nil {
		return data, nil
	}
	host := strings.HasPrefix(path, "http/")
	if old, err := parseDSL(path, data, true); err == nil {
		if (old.http.Version != 0) != host || old.http.Version != 0 && old.http.Audience != "user" {
			return nil, fmt.Errorf("%s: unexpected source kind", path)
		}
		return migrateFile(path, old)
	}
	var f sourceFile
	var dst any = &f.domainSource
	if host {
		dst = &f.http
	}
	tree, err := decodeLegacy(path, data, dst)
	if err != nil {
		return nil, fmt.Errorf("%w (legacy reader: %v)", nativeErr, err)
	}
	if host && f.http.Version != 1 || !host && f.Version != 1 {
		return nil, fmt.Errorf("%s: expected version 1", path)
	}
	f.collectComments(tree)
	return migrateFile(path, f)
}
func migrateFile(path string, f sourceFile) ([]byte, error) {
	if f.http.Version != 0 && f.http.Audience != "user" {
		return nil, fmt.Errorf("%s: expected user audience", path)
	}
	// Service is the only reserved interface name. Apply the same
	// deterministic rename to references even in other source files.
	if fields, ok := f.Types["Service"]; ok {
		if _, exists := f.Types["ServiceDTO"]; exists {
			return nil, fmt.Errorf("%s: rename Service or ServiceDTO before migration", path)
		}
		f.Types["ServiceDTO"] = fields
		delete(f.Types, "Service")
	}
	// Domain DSL bindings belong to the host. Drop only the old resource
	// label; keep HTTP patterns, execution modes and RPC method names.
	for name, def := range f.Operations {
		if !resource.MatchString("v1/" + def.Resource) {
			return nil, fmt.Errorf("%s: invalid resource %s", path, def.Resource)
		}
		if def.Input == "Service" {
			def.Input = "ServiceDTO"
		}
		if def.Output == "Service" {
			def.Output = "ServiceDTO"
		}
		def.Resource = strings.ToLower(name)
		f.Operations[name] = def
	}
	out := f.render()
	got, err := parseSource(path, out)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(f.normalized(), got.normalized()) {
		return nil, fmt.Errorf("%s: migration would change declarations", path)
	}
	return out, nil
}
func (f sourceFile) normalized() sourceFile {
	f.locations = nil
	f.groups = nil
	if len(f.Permissions) == 0 {
		f.Permissions = nil
	}
	if len(f.Types) == 0 {
		f.Types = nil
	}
	if len(f.Operations) == 0 {
		f.Operations = nil
	}
	if len(f.Events) == 0 {
		f.Events = nil
	}
	if len(f.Errors) == 0 {
		f.Errors = nil
	}
	for i, e := range f.Events {
		f.Events[i].line = 0
		if len(e.Fields) == 0 {
			f.Events[i].Fields = nil
		}
		for j := range e.Fields {
			e.Fields[j].line = 0
		}
	}
	for i := range f.Errors {
		f.Errors[i].line = 0
	}
	for i := range f.http.Routes {
		r := &f.http.Routes[i]
		r.Location, r.Source, r.Line = "", "", 0
		if len(r.Bind) == 0 {
			r.Bind = nil
		}
	}
	return f
}

func (f *sourceFile) collectComments(tree *yaml.Node) {
	var visit func(*yaml.Node)
	visit = func(n *yaml.Node) {
		for _, text := range []string{n.HeadComment, n.LineComment, n.FootComment} {
			if text == "" {
				continue
			}
			for _, c := range strings.Split(text, "\n") {
				f.comments = append(f.comments, "//"+strings.TrimPrefix(c, "#"))
			}
		}
		for _, c := range n.Content {
			visit(c)
		}
	}
	visit(tree)
}
