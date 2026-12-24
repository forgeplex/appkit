package manifest

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// These types exist only at the YAML boundary. Every downstream consumer sees
// the same ordered Targets and Handlers, never the source maps.
type application struct {
	Target `yaml:",inline"`
	HTTP   map[string]httpEntry `yaml:"http"`
	Tasks  []yaml.Node          `yaml:"tasks"`
}

type httpEntry struct {
	Services []yaml.Node `yaml:"services"`
}

func surfaceKey(s string) string {
	if s == "" {
		return "default"
	}
	return s
}

func validOwner(name string) bool {
	return binding.MatchString(name) && name != "all" && name != "remote" && name != "appkit-bus"
}

// A Consumer without a separate registration name uses the entire topic.
var taskName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*(\.[A-Za-z][A-Za-z0-9_-]*)*$`)

// The system executable and the default listener precede their siblings.
func orderedNames[V any](members map[string]V, first string) []string {
	keys := slices.Sorted(maps.Keys(members))
	if i := slices.Index(keys, first); i > 0 {
		copy(keys[1:i+1], keys[:i])
		keys[0] = first
	}
	return keys
}

func (p *Project) selectApplications(apps map[string]application) error {
	for _, name := range orderedNames(apps, p.System) {
		a := apps[name]
		t := a.Target
		t.Name = name
		if t.Mode == "" {
			t.Mode = "postgres"
		}
		if a.Tasks != nil {
			t.Tasks = make([]string, 0, len(a.Tasks))
			seen := map[string]bool{}
			for _, task := range a.Tasks {
				v := task.Value
				module, ref, _ := strings.Cut(v, ".")
				if task.Kind != yaml.ScalarNode || !validOwner(module) || !taskName.MatchString(ref) || seen[v] {
					return fmt.Errorf(".appkit.yml:%d: applications.%s.tasks 需要不重复的 module.worker 或 module.Consumer 引用，得到 %q", task.Line, name, v)
				}
				t.Tasks = append(t.Tasks, v)
				seen[v] = true
			}
		}
		// Preserve service order within each owner.
		for _, key := range orderedNames(a.HTTP, "default") {
			entry := a.HTTP[key]
			surface := key
			if key == "default" {
				surface = ""
			}
			if len(entry.Services) == 0 {
				return fmt.Errorf("applications.%s.http.%s: 需要非空 services 列表", name, key)
			}
			for _, node := range entry.Services {
				h, err := serviceHandler(node)
				if err != nil {
					return fmt.Errorf(".appkit.yml:%d: applications.%s.http.%s.services: %w", node.Line, name, key, err)
				}
				h.Surface = surface
				t.Handlers = append(t.Handlers, h)
			}
		}
		p.Targets = append(p.Targets, t)
	}
	return nil
}

func serviceHandler(n yaml.Node) (Handler, error) {
	if n.Kind == yaml.ScalarNode {
		return Handler{Adapter: n.Value}, nil
	}
	var h Handler
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			switch k.Value {
			case "service":
				h.Adapter = v.Value
			case "module":
				h.Module = v.Value
			default:
				return Handler{}, fmt.Errorf("未知字段 %q，仅允许 service 和 module", k.Value)
			}
		}
	}
	if h.Adapter == "" || h.Module == "" {
		return Handler{}, fmt.Errorf("需要服务路径或 {service: 包路径, module: 所属模块}")
	}
	return h, nil
}

// Check nodes before typed decoding. YAML null entries silently disappear from
// slices and merge keys can bypass checks of an explicitly selected service.
// Strict still checks known fields and rejects a second document.
func checkDeclaration(n *yaml.Node, keys []string) error {
	fail := func(reason string) error {
		return fmt.Errorf(".appkit.yml:%d: %s %s", n.Line, strings.Join(keys, "."), reason)
	}
	if n.Kind == yaml.AliasNode || n.ShortTag() == "!!merge" {
		return fail("不允许 YAML 别名或合并键，请直接声明")
	}
	inApp := len(keys) > 0 && keys[0] == "applications"
	if inApp {
		switch {
		case len(keys) == 1 && (n.Kind != yaml.MappingNode || len(n.Content) == 0):
			return fail("必须是非空应用映射")
		case len(keys) == 3 && keys[2] == "http" && (n.Kind != yaml.MappingNode || len(n.Content) == 0):
			return fail("需要非空入口映射，请用 http.<入口>.services")
		case len(keys) == 3 && keys[2] == "tasks" && n.Kind != yaml.SequenceNode:
			return fail("需要任务引用列表，原 tasks: true 请改为 commandFlags: true")
		case len(keys) == 3 && (keys[2] == "commandFlags" || keys[2] == "requestGuard" || keys[2] == "observeResponse"):
			if n.ShortTag() != "!!bool" {
				return fail("需要布尔值")
			}
		case n.Kind == yaml.ScalarNode && (n.ShortTag() != "!!str" || n.Value == ""):
			return fail("需要非空字符串，不允许 null")
		}
	}
	if n.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Kind == yaml.AliasNode || k.ShortTag() == "!!merge" {
				return checkDeclaration(k, keys)
			}
			if inApp && (k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" || k.Value == "" || seen[k.Value]) {
				return fmt.Errorf(".appkit.yml:%d: %s 键名无效或重复 %q", k.Line, strings.Join(keys, "."), k.Value)
			}
			seen[k.Value] = true
			if len(keys) == 0 || inApp && (len(keys) == 2 || len(keys) == 4 && keys[2] == "http") {
				switch k.Value {
				case "targets", "surfaces", "handlers":
					return fmt.Errorf(".appkit.yml:%d: %s 已移除，请在 applications.<程序>.http.<入口>.services 中声明，默认入口为 default", k.Line, k.Value)
				case "middleware":
					return fmt.Errorf(".appkit.yml:%d: middleware 已移除，请在 HTTP DSL 声明 @middleware", k.Line)
				case "contract":
					return fmt.Errorf(".appkit.yml:%d: http.default.contract 已移除，请使用 applications.<程序>.http.<入口>.services 与 http/*.appkit adapter", k.Line)
				case "session":
					return fmt.Errorf(".appkit.yml:%d: applications.<程序>.session 已移除，请在 http/*.appkit 中声明访问策略与 @middleware", k.Line)
				}
			}
			if err := checkDeclaration(v, append(keys, k.Value)); err != nil {
				return err
			}
		}
	} else {
		if n.Kind == yaml.SequenceNode {
			keys = append(keys, "[]")
		}
		for _, child := range n.Content {
			if err := checkDeclaration(child, keys); err != nil {
				return err
			}
		}
	}
	return nil
}
