package boundary

import (
	"fmt"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
)

// A field is unique in a project. Match on the field so a changed binding
// cannot hide in two lists of unrelated additions and removals.
type consumption struct {
	service, instance string
	methods           map[string]string
	line              int
}

func consumerScopes(p *manifest.Project, app assembly.Report, values map[string]string) map[string]consumption {
	scopes := map[string]consumption{}
	for _, pkg := range p.Packages {
		for _, u := range pkg.Consumes {
			instance := "默认"
			if u.Name != "" {
				instance = "name=" + u.Name
			}
			if u.NameFrom != "" {
				instance = "nameFrom=" + u.NameFrom
			}
			key := "消费 " + u.Field
			c := consumption{service: pkg.Path + "." + u.Type, instance: instance, line: u.MethodsLine}
			scope := "全服务"
			if pin, ok := app.ConsumerContracts[u.Field]; ok {
				scope = "仅 " + strings.Join(u.Methods, ",")
				values[key+" 固定契约"] = pin.Version + " " + pin.Sum
				c.methods = map[string]string{}
				for _, m := range pin.Methods {
					req, resp := "context.Context", "error"
					if m.Request != "" {
						req += ", " + m.Request
					}
					if m.Response != "" {
						resp = "(" + m.Response + ", error)"
					}
					sig := fmt.Sprintf("%s(%s) %s", m.Name, req, resp)
					values[key+" 方法 "+m.Name] = sig
					c.methods[m.Name] = sig
				}
			}
			values[key] = fmt.Sprintf("%s %s optional=%t %s", c.service, c.instance, u.Optional, scope)
			scopes[key] = c
		}
	}
	return scopes
}

// The normal +/- rows and digest include the complete pin and signature.
// Describe scope transitions separately so a reviewer can spot widening even
// when request/response types, versions and instance names change together.
func consumptionChanges(before, after map[string]consumption) []string {
	var changes []string
	for key, old := range before {
		next, ok := after[key]
		if !ok {
			changes = append(changes, "移除"+key)
			continue
		}
		if old.service != next.service {
			changes = append(changes, key+" 更换服务 "+old.service+" → "+next.service)
		}
		if old.instance != next.instance {
			changes = append(changes, key+" 更换实例 "+old.instance+" → "+next.instance)
		}
		switch {
		case old.methods == nil && next.methods != nil:
			changes = append(changes, key+" 收窄全服务")
		case old.methods != nil && next.methods == nil:
			changes = append(changes, key+" 扩大至全服务")
		case next.methods != nil:
			for name, sig := range old.methods {
				if now, ok := next.methods[name]; !ok {
					changes = append(changes, key+" 收窄移除方法 "+name)
				} else if sig != now {
					changes = append(changes, fmt.Sprintf("%s 签名变化 .appkit.yml:%d %s → .appkit.yml:%d %s", key, old.line, sig, next.line, now))
				}
			}
			for name := range next.methods {
				if _, ok := old.methods[name]; !ok {
					changes = append(changes, key+" 新增方法 "+name)
				}
			}
		}
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			changes = append(changes, "新增"+key)
		}
	}
	return changes
}

// Preserve the rest of the YAML declaration verbatim in the approval snapshot,
// but method order is not a policy change. ParseV2 has validated the items.
func normalizeMethodSets(decl map[string]any) {
	packages, _ := decl["packages"].([]any)
	for _, item := range packages {
		pkg, _ := item.(map[string]any)
		uses, _ := pkg["consumes"].([]any)
		for _, v := range uses {
			u, _ := v.(map[string]any)
			methods, _ := u["methods"].([]any)
			slices.SortFunc(methods, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		}
	}
}
