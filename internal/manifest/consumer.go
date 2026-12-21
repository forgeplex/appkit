package manifest

import (
	"fmt"
	"go/token"
	"slices"

	"go.yaml.in/yaml/v3"
)

// Decode the methods node as well as the typed declaration. YAML null and
// omission both decode to a nil slice, but only omission can mean full service.
func (p *Project) consumerMethods(data []byte) error {
	if !slices.ContainsFunc(p.Packages, func(pkg Package) bool { return len(pkg.Consumes) > 0 }) {
		return nil
	}
	var locations struct {
		Packages []struct {
			Consumes []struct {
				Methods yaml.Node `yaml:"methods"`
			} `yaml:"consumes"`
		} `yaml:"packages"`
	}
	if err := yaml.Unmarshal(data, &locations); err != nil {
		return fmt.Errorf(".appkit.yml: %w", err)
	}
	for i, pkg := range p.Packages {
		for j := range pkg.Consumes {
			u := &pkg.Consumes[j]
			n := locations.Packages[i].Consumes[j].Methods
			if n.Kind == 0 && u.Methods == nil {
				continue
			}
			u.MethodsLine = n.Line
			if n.Kind != yaml.SequenceNode || len(u.Methods) == 0 || len(u.Methods) != len(n.Content) {
				return fmt.Errorf(".appkit.yml:%d: %s consumes %s 的 methods 必须为非空方法列表", n.Line, pkg.Path, u.Field)
			}
			if u.Type == "StreamingServiceV2" {
				return fmt.Errorf(".appkit.yml:%d: %s consumes %s 的 methods 不支持流式服务", n.Line, pkg.Path, u.Field)
			}
			seen := map[string]bool{}
			for k, name := range u.Methods {
				item := n.Content[k]
				if item.ShortTag() != "!!str" || !token.IsIdentifier(name) || !token.IsExported(name) || seen[name] {
					return fmt.Errorf(".appkit.yml:%d: %s consumes %s 的 methods 需要不重复的导出方法名，得到 %q", item.Line, pkg.Path, u.Field, name)
				}
				seen[name] = true
			}
			slices.Sort(u.Methods)
		}
	}
	return nil
}
