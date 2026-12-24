package manifest

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/module"
)

// Session fixes an independently reviewed provider and permission ceiling.
type Session struct {
	Provider    string   `yaml:"provider"`
	Policy      string   `yaml:"policy"`
	Permissions []string `yaml:"permissions"`
}

// Target names a generated cmd/<name>/main.go. Flags and adapter selection
// belong to the executable, never to an individual domain or business route.
type Target struct {
	Assembly string    `yaml:"assembly"`
	Handlers []Handler `yaml:"-"`
	HTTP     string    `yaml:"-"`
	Session  *Session  `yaml:"session"`

	ObserveResponse bool                    `yaml:"observeResponse"`
	RequestGuard    bool                    `yaml:"requestGuard"`
	ExposurePresets map[string]string       `yaml:"exposurePresets"`
	Exposure        map[string]HTTPExposure `yaml:"exposure"`
	Name            string                  `yaml:"-"`
	Mode            string                  `yaml:"mode"`
	CommandFlags    bool                    `yaml:"commandFlags"`
	// A nil list retains the existing module lifecycle. An explicit empty
	// list selects no optional workers or consumers.
	Tasks []string `yaml:"-"`
}

// Handler selects the HTTP declaration of one transport package. The
// executable owns the surface, never the local method or access policy.
// Module identifies the owner for local handlers. Domain protocols already
// carry their module identities in the resolved declaration.
type Handler struct {
	Adapter string `yaml:"adapter" json:"adapter"`
	Module  string `yaml:"module" json:"module,omitempty"`
	Surface string `yaml:"surface" json:"surface,omitempty"`
}

// Owner returns the explicit owner or a usable package basename. Only the
// resolved HTTP DSL knows whether the service needs a local owner at all.
func (h Handler) Owner() string {
	if h.Module != "" {
		return h.Module
	}
	if name := path.Base(h.Adapter); validOwner(name) {
		return name
	}
	return ""
}

// Adapters grants narrowly scoped capabilities to exact directories. Neither
// descendants nor sibling packages inherit these capabilities. Changes belong
// to the protected boundary, including when the path itself does not change.
type Adapters struct {
	Composition []string `yaml:"composition"`
	Storage     []string `yaml:"storage"`
	Transport   []string `yaml:"transport"`
	SQL         []string `yaml:"sql"`
}

var permissionCode = regexp.MustCompile(`^[a-z][a-z0-9]*:[a-z][a-z0-9]*(_[a-z][a-z0-9]*)*$`)
var middlewareName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// ValidMiddlewareName restricts generated struct fields to exported identifiers.
func ValidMiddlewareName(name string) bool { return middlewareName.MatchString(name) }

var commandName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

func (p Project) validateTargets() error {
	for _, t := range p.Targets {
		if t.HTTP == "" && t.Session == nil {
			continue
		}
		if p.Kind != "system" || !commandName.MatchString(t.HTTP) || t.Session == nil || t.Exposure != nil || t.ExposurePresets != nil || p.Exposure != nil || (t.Mode != "postgres" && !(t.Mode == "embedded" && t.RequestGuard)) {
			return fmt.Errorf("applications.%s.http.default.contract requires a session, HTTP program and no exposure or presets", t.Name)
		}
		session := t.Session
		if session.Policy == "" || len(session.Permissions) == 0 {
			return fmt.Errorf("target %s: session policy and permission ceiling required", t.Name)
		}
		if err := validateExposure(map[string]HTTPExposure{"app.Operation": {Audience: "user", Policy: session.Policy, Provider: session.Provider}}); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, code := range session.Permissions {
			if !permissionCode.MatchString(code) || seen[code] {
				return fmt.Errorf("target %s: invalid or repeated permission %q", t.Name, code)
			}
			seen[code] = true
		}
	}

	groups := []struct {
		name  string
		paths []string
	}{
		{"composition", p.Adapters.Composition}, {"storage", p.Adapters.Storage}, {"transport", p.Adapters.Transport}, {"sql", p.Adapters.SQL},
	}
	if len(p.Targets) == 0 {
		for _, g := range groups {
			if len(g.paths) != 0 {
				return fmt.Errorf("adapters 仅允许在声明 applications 的 system 中使用")
			}
		}
		return nil
	}
	if p.Kind != "system" || p.HasRemotes() {
		return fmt.Errorf("applications 只允许系统装配，不能与自动远程绑定混用")
	}
	seen := map[string]bool{}
	assemblies := map[string]bool{}
	for _, v := range p.Targets {
		if !commandName.MatchString(v.Name) || module.CheckImportPath("cmd/"+v.Name) != nil || v.Name == "internal" || v.Name == "vendor" || seen[v.Name] {
			return fmt.Errorf("applications 中命令名称无效或重复 %q", v.Name)
		}
		seen[v.Name] = true
		if a := v.Assembly; a != "" {
			if v.Mode != "embedded" || assemblies[a] || strings.HasPrefix(a, "cmd/") || !slices.Contains(p.Adapters.Composition, a) || !slices.ContainsFunc(v.Handlers, func(h Handler) bool { return h.Adapter == a }) {
				return fmt.Errorf("target %s: assembly requires an exclusive embedded composition package selected in http services", v.Name)
			}
			assemblies[a] = true
		}
		if v.Handlers != nil && (len(v.Handlers) == 0 || v.Mode == "command") {
			return fmt.Errorf("target %s: http services require a non-empty list on an HTTP application", v.Name)
		}
		adapters := map[[2]string]bool{}
		owners := map[string]string{}
		for _, h := range v.Handlers {
			key := [2]string{h.Surface, h.Adapter}
			if !slices.Contains(p.Adapters.Transport, h.Adapter) || adapters[key] {
				return fmt.Errorf("applications.%s.http.%s.services: expected a unique transport adapter, got %q", v.Name, surfaceKey(h.Surface), h.Adapter)
			}
			adapters[key] = true
			if owner, ok := owners[h.Adapter]; ok && owner != h.Owner() {
				return fmt.Errorf("applications.%s.http: service %q must use the same module on every entry", v.Name, h.Adapter)
			}
			owners[h.Adapter] = h.Owner()
			if v.Assembly != "" && strings.HasPrefix(h.Adapter, "cmd/") {
				return fmt.Errorf("target %s: embedded assembly cannot import cmd/ packages", v.Name)
			}
			if owner, isCmd := p.TargetIn(h.Adapter); isCmd && owner.Name != v.Name {
				return fmt.Errorf("target %s: cannot import another command %q", v.Name, h.Adapter)
			}
			if h.Module != "" && !validOwner(h.Module) {
				return fmt.Errorf("applications.%s.http.%s.services: invalid service module %q", v.Name, surfaceKey(h.Surface), h.Module)
			}
			if h.Surface != "" && !binding.MatchString(h.Surface) {
				return fmt.Errorf("applications.%s.http: invalid entry %q", v.Name, h.Surface)
			}
		}
		if v.ObserveResponse && v.Mode != "postgres" {
			return fmt.Errorf("observeResponse 仅允许 postgres HTTP 目标")
		}
		if v.RequestGuard && v.Mode != "embedded" && v.Mode != "postgres" {
			return fmt.Errorf("requestGuard 仅允许 postgres 或 embedded HTTP 目标")
		}
		switch v.Mode {
		case "postgres":
		case "command", "embedded":
			if v.Tasks != nil || v.CommandFlags {
				return fmt.Errorf("仅 postgres 程序可以声明 tasks 或 commandFlags")
			}
		default:
			return fmt.Errorf("applications.%s 需要指定 postgres、command 或 embedded 模式", v.Name)
		}
	}
	for _, target := range p.Targets {
		if target.ExposurePresets == nil {
			continue
		}
		if target.Name != p.System || target.Mode != "postgres" || len(target.ExposurePresets) == 0 {
			return fmt.Errorf("exposurePresets 仅允许 postgres 主程序声明非空映射")
		}
		used := map[string]bool{}
		for role, name := range target.ExposurePresets {
			sibling, ok := p.TargetIn("cmd/" + name)
			if !commandName.MatchString(role) || role == "all" || !ok || name == target.Name || used[name] || sibling.Mode != "postgres" || len(sibling.Exposure) == 0 {
				return fmt.Errorf("exposurePresets.%s 必须指向独立且不重复的 postgres HTTP 子程序 %q", role, name)
			}
			used[name] = true
			if sibling.RequestGuard && !target.RequestGuard {
				return fmt.Errorf("exposurePresets.%s 不能忽略 %s 的 requestGuard，请在主程序保留入口保护", role, name)
			}
			for _, h := range sibling.Handlers {
				if strings.HasPrefix(h.Adapter, "cmd/"+sibling.Name+"/") || h.Adapter == "cmd/"+sibling.Name {
					return fmt.Errorf("exposurePresets.%s cannot import command %q", role, h.Adapter)
				}
			}
			for op, binding := range sibling.Exposure {
				base, exists := target.Exposure[op]
				// The selected modules may supply a different implementation of the same policy.
				base.Provider = binding.Provider
				if !exists || base != binding {
					return fmt.Errorf("exposurePresets.%s 不能新增操作或改变访问策略 %s", role, op)
				}
			}
		}
	}
	if !seen[p.System] {
		return fmt.Errorf("applications 必须包含主程序 %q", p.System)
	}
	for _, g := range groups {
		visited := map[string]bool{}
		for _, v := range g.paths {
			if module.CheckImportPath(v) != nil || path.Clean(v) != v || strings.ContainsAny(v, "\\:") || visited[v] {
				return fmt.Errorf("adapters.%s 目录名无效或重复 %q", g.name, v)
			}
			for _, part := range strings.Split(v, "/") {
				if part == "vendor" || strings.HasPrefix(part, ".") {
					return fmt.Errorf("adapters 不允许隐藏目录或 vendor %q", v)
				}
			}
			if strings.HasPrefix(v, "cmd/") && !strings.HasPrefix(v, "cmd/internal/") && !seen[strings.TrimPrefix(v, "cmd/")] {
				return fmt.Errorf("adapters 引用了未声明的命令 %q", v)
			}
			if Under(v, "internal/"+p.System) {
				return fmt.Errorf("业务目录 %q 不能声明为适配器", v)
			}
			if g.name == "storage" && slices.Contains(p.Adapters.Transport, v) {
				return fmt.Errorf("transport 与 storage 必须在不同的包 %q", v)
			}
			if g.name == "composition" {
				if t, ok := p.TargetIn(v); ok && t.Mode == "command" {
					return fmt.Errorf("command 不能作为系统装配包 %q", v)
				}
			}
			if strings.HasPrefix(v, "docs/") || strings.HasPrefix(v, "sdk/") {
				return fmt.Errorf("独立交付物不能注册系统适配器 %q", v)
			}
			visited[v] = true
		}
	}
	return nil
}

// IsHTTPAssembly reports whether an embedded target delegates its
// generated application constructor to this exact composition package.
func (p Project) IsHTTPAssembly(dir string) bool {
	return dir != "" && slices.ContainsFunc(p.Targets, func(t Target) bool { return t.Assembly == dir })
}

// TargetIn finds the exact command package. It grants no capability to its children.
func (p Project) TargetIn(dir string) (Target, bool) {
	for _, v := range p.Targets {
		if "cmd/"+v.Name == dir {
			return v, true
		}
	}
	return Target{}, false
}

// ProtectAdapter includes every production source in a privileged package in the approval digest.
func (p Project) ProtectAdapter(rel string) bool {
	d := path.Dir(rel)
	if strings.HasSuffix(rel, ".sql") {
		return slices.Contains(p.Adapters.SQL, d)
	}
	return strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") && p.GoAdapter(d)
}

// GoAdapter reports whether d is an exact Go adapter package.
func (p Project) GoAdapter(d string) bool {
	return slices.Contains(p.Adapters.Composition, d) || slices.Contains(p.Adapters.Transport, d) || slices.Contains(p.Adapters.Storage, d)
}
