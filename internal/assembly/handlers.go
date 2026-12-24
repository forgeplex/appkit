package assembly

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
)

const embeddedTargetFile = "appkit_target.gen.go"

// A package supplies exactly one Handler. Domain protocols in the same
// declaration already belong to the original domain module.
func (m model) handlerProblems() []Problem {
	var problems []Problem
	selected := map[string]bool{}
	for _, target := range m.Targets {
		muxes := map[string]*http.ServeMux{"": http.NewServeMux()}
		for _, r := range m.packages.httpSets[target.Name].Routes {
			if err := r.CheckPattern(muxes[""]); err != nil {
				problems = append(problems, Problem{r.Source, r.Line, err.Error()})
			}
		}
		for _, h := range target.Handlers {
			set, ok := m.packages.adapters[h.Adapter]
			if !ok {
				problems = append(problems, Problem{declaration, 1, fmt.Sprintf("target %s: missing http/*.appkit for adapter %q", target.Name, h.Adapter)})
				continue
			}
			selected[h.Adapter] = true
			if h.Adapter == target.Assembly && !set.LocalHandlers() {
				problems = append(problems, Problem{declaration, 1, fmt.Sprintf("applications.%s.assembly requires a local Handler in %q", target.Name, h.Adapter)})
			}
			if set.LocalHandlers() && h.Owner() == "" {
				problems = append(problems, Problem{declaration, 1, fmt.Sprintf("applications.%s.http: 请为本地服务 %q 明确指定所属模块 {service: %s, module: 模块名}", target.Name, h.Adapter, h.Adapter)})
			}
			if !set.LocalHandlers() && h.Module != "" {
				problems = append(problems, Problem{declaration, 1, fmt.Sprintf("applications.%s.http: only a local service may specify module for %q", target.Name, h.Adapter)})
			}
			if muxes[h.Surface] == nil {
				muxes[h.Surface] = http.NewServeMux()
			}
			for _, r := range set.Routes {
				if err := r.CheckPattern(muxes[h.Surface]); err != nil {
					problems = append(problems, Problem{r.Source, r.Line, fmt.Sprintf("target %s surface %q: %s", target.Name, h.Surface, err)})
				}
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(m.packages.adapters)) {
		set := m.packages.adapters[key]
		r := set.Routes[0]
		if !selected[key] {
			problems = append(problems, Problem{r.Source, r.Line, fmt.Sprintf("请在 .appkit.yml 的 applications.<程序>.http.<入口>.services 中选择 %q，再执行 appkit gen app", key)})
		} else if set.LocalHandlers() && set.Constructor == nil {
			problems = append(problems, Problem{r.Source, r.Line, fmt.Sprintf("请在 %s 提供 func NewHandler(deps...) *Handler 或 (*Handler, error)，再执行 appkit gen app", key)})
		}
	}
	return problems
}

// handlerPlan is the target-specific projection of the resolved HTTP sets.
// Owner order follows the enabled appkit modules. Within one owner keep the
// declared handler order and, within one handler, the original DSL order.
type handlerPlan struct {
	Role     string
	Owners   map[string][]handlerPackage
	Bindings []handlerPackage
}
type handlerPackage struct {
	manifest.Handler
	Prefix string
	Binder string
	First  bool
	Routes []gen.HTTPRoute
}
type handlerPlans struct {
	Imports     map[string]string
	Local, HTTP bool
	Plans       []handlerPlan
}

func (m model) HandlerPlans() handlerPlans {
	all := handlerPlans{Imports: map[string]string{}}
	presets := m.ExposurePresets()
	roles := slices.Sorted(maps.Keys(presets))
	for _, role := range append(roles, "") {
		t := m.Target
		if role != "" {
			t = presets[role].Target
		}
		plan := handlerPlan{Role: role, Owners: map[string][]handlerPackage{}}
		binders := map[string]string{}
		for _, h := range t.Handlers {
			set := m.packages.adapters[h.Adapter]
			pkg := handlerPackage{Handler: h}
			for _, r := range set.Routes {
				if r.Expose != "" {
					pkg.Routes = append(pkg.Routes, r)
				}
			}
			if set.LocalHandlers() {
				pkg.Module = h.Owner()
			}
			plan.Bindings = append(plan.Bindings, pkg)
			all.HTTP = true
			if !set.LocalHandlers() {
				continue
			}
			pkg.Binder = binders[h.Adapter]
			if pkg.Binder == "" {
				pkg.First = true
				pkg.Binder = "bind" + strconv.Itoa(len(binders))
				binders[h.Adapter] = pkg.Binder
			}
			if pkg.First && h.Adapter != "cmd/"+m.Target.Name && h.Adapter != m.Target.Assembly {
				imp := m.Module + "/" + h.Adapter
				if all.Imports[imp] == "" {
					all.Imports[imp] = "httpAdapter" + strconv.Itoa(len(all.Imports))
				}
				pkg.Prefix = all.Imports[imp] + "."
			}
			plan.Owners[pkg.Module] = append(plan.Owners[pkg.Module], pkg)
			all.Local = true
		}
		all.Plans = append(all.Plans, plan)
	}
	return all
}

func (m model) handlerAccess(report *Report) {
	for _, target := range m.Targets {
		if target.Assembly != "" {
			report.Access["HTTP "+target.Name+" assembly"] = RouteAccess{Policy: target.Assembly}
		}
		if target.Tasks != nil {
			report.Access["Application "+target.Name+" tasks"] = RouteAccess{Policy: strings.Join(target.Tasks, ",")}
		}
		for i, h := range target.Handlers {
			if m.packages.adapters[h.Adapter].LocalHandlers() {
				h.Module = h.Owner()
			}
			report.Access[fmt.Sprintf("HTTP %s handler %d %s", target.Name, i, h.Adapter)] = RouteAccess{Policy: fmt.Sprintf("module=%q surface=%q", h.Module, h.Surface)}
		}
	}
}

func generatedRegistration(name string) bool {
	return name == "AppKitRegisterHTTP" || name == "RegisterRoutes" || strings.HasPrefix(name, "mount") && strings.HasSuffix(name, "HTTP") && len(name) > len("mountHTTP")
}
