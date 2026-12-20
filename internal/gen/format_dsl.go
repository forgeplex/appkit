package gen

import (
	"bytes"
	"fmt"
	"reflect"

	yaml "go.yaml.in/yaml/v3"
)

// FormatDSL retains source order and comments. Refuse to rewrite if YAML
// encoding changes a scalar, drops comments or cannot reach a fixed point.
func FormatDSL(path string, data []byte) ([]byte, error) {
	encode := func(data []byte) ([]byte, []string, error) {
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, nil, err
		}
		var values []string
		var visit func(*yaml.Node)
		visit = func(n *yaml.Node) {
			values = append(values, fmt.Sprint(n.Kind), n.Tag, n.Value, n.HeadComment, n.LineComment, n.FootComment)
			for _, c := range n.Content {
				visit(c)
			}
		}
		visit(&doc)
		var b bytes.Buffer
		enc := yaml.NewEncoder(&b)
		enc.SetIndent(2)
		if err := enc.Encode(&doc); err != nil {
			return nil, nil, err
		}
		if err := enc.Close(); err != nil {
			return nil, nil, err
		}
		return b.Bytes(), values, nil
	}
	out, before, err := encode(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	again, after, err := encode(out)
	if err != nil || !bytes.Equal(out, again) || !reflect.DeepEqual(before, after) {
		return nil, fmt.Errorf("%s: cannot safely preserve DSL values and comments", path)
	}
	return out, nil
}
