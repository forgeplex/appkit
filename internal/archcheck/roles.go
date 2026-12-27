package archcheck

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/contractpin"
	"github.com/forgeplex/appkit/internal/doctor"
	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

// The root and contract are two independent builds. Do not merge their
// selections, import sites, go.sum files or module identities.
func checkModuleRoles(dir string, cfg *Config, imports []importSite) []Violation {
	var vs []Violation
	for _, prefix := range []string{"", "contract/"} {
		file := prefix + "go.mod"
		raw, state, err := workspace.ReadFile(dir, file, 8<<20)
		if err == nil && !state.Exists && prefix != "" && cfg.Kind == KindSystem {
			continue
		}
		root := cfg.Module
		if prefix != "" {
			root += "/contract"
		}
		mod, parseErr := modfile.Parse(file, raw, nil)
		if err != nil || parseErr != nil || mod.Module == nil || mod.Module.Mod.Path != root {
			vs = append(vs, Violation{File: file, Msg: "无法核验模块 " + root})
			continue
		}
		sums, _, err := workspace.ReadFile(dir, prefix+"go.sum", 8<<20)
		if err != nil {
			vs = append(vs, Violation{File: prefix + "go.sum", Msg: root + " 无法读取校验和"})
			continue
		}
		selected, err := doctor.StandaloneModules(filepath.Join(dir, prefix), mod, contractpin.CacheRoot())
		if err != nil {
			vs = append(vs, Violation{File: file, Msg: root + ": " + err.Error()})
			continue
		}
		g := roleGraph{
			cfg: cfg, root: root, file: file, selected: selected,
			verified: manifest.ModuleRoles{root: cfg.Roles[cfg.Module]},
			edges:    map[string][]string{}, problems: map[string][]string{}, lines: map[string]int{},
		}
		if prefix == "" {
			for _, m := range cfg.Project.Modules {
				if selected[m.Path].Version == "" {
					g.problem(root, "modules 未选中声明的域模块 "+m.Path)
				}
			}
		}
		for _, site := range imports {
			if underDir(site.file, "contract") == (prefix != "") {
				g.addImport(root, site)
			}
		}
		g.addRequires(root, mod)
		g.checkDependencies(sums)
		vs = append(vs, g.diagnostics()...)
	}
	return vs
}

type roleGraph struct {
	cfg             *Config
	root, file      string
	selected        map[string]doctor.SelectedModule
	verified        manifest.ModuleRoles
	edges, problems map[string][]string
	lines           map[string]int
	indirect        []string
	unresolved      []Violation
	sites           []importSite
}

func (g *roleGraph) problem(dep, msg string) {
	g.problems[dep] = append(g.problems[dep], msg)
}

func (g *roleGraph) managed(dep string) bool {
	p := g.cfg.Project
	if frameworkpin.Is(dep) {
		return false
	}
	return p.Managed(dep) || g.cfg.Roles[dep].Kind != "" || slices.Contains(p.AllowRequires, dep) ||
		slices.ContainsFunc(p.Libraries, func(pkg string) bool { return g.provider(pkg) == dep })
}

// Find the closest actual module boundary, never the nearest catalog entry.
// In particular an independent sdk/go.mod shadows its parent for sdk/... .
func (g *roleGraph) provider(pkg string) string {
	for name := pkg; name != "." && name != "/" && name != ""; name = path.Dir(name) {
		if _, ok := g.selected[name]; ok {
			return name
		}
	}
	return ""
}

func (g *roleGraph) addImport(from string, site importSite) {
	dep := g.provider(site.pkg)
	p := g.cfg.Project
	contract := p.ContractModule(site.pkg)
	if contract != "" && dep != contract || dep == "" && (p.Managed(site.pkg) || slices.Contains(p.Libraries, site.pkg)) {
		msg := fmt.Sprintf("import %s 未找到选中模块", site.pkg)
		if contract != "" {
			msg += " " + contract
		}
		if from == g.root {
			g.unresolved = append(g.unresolved, Violation{File: site.file, Line: site.line, Msg: from + ": " + msg})
		} else {
			g.problem(from, fmt.Sprintf("%s:%d %s", site.file, site.line, msg))
		}
		return
	}
	if dep == "" || dep == from {
		return
	}
	g.edges[from] = append(g.edges[from], dep)
	if from == g.root {
		g.sites = append(g.sites, site)
	}
}

func (g *roleGraph) addRequires(from string, f *modfile.File) {
	seen := map[string]bool{}
	for _, r := range f.Require {
		dep := r.Mod.Path
		if seen[dep] {
			g.problem(from, "重复 require "+dep)
		}
		seen[dep] = true
		if _, ok := g.selected[dep]; !ok {
			if g.managed(dep) {
				g.problem(from, fmt.Sprintf("require %s 未找到选中版本", r.Mod))
			}
			continue
		}
		if from == g.root {
			g.lines[dep] = r.Syntax.Start.Line
			if r.Indirect {
				g.indirect = append(g.indirect, dep)
				continue
			}
		}
		g.edges[from] = append(g.edges[from], dep)
	}
}

// Go lists pruned third-party leaves even when it never reads their .mod
// files. Do not invent requirements from a warmer cache. Always verify
// governed modules and follow their immediate intermediaries, including
// back-edges to a System already in the build list.
func (g *roleGraph) checkDependencies(sums []byte) {
	var pruned []string
	for _, dep := range slices.Sorted(maps.Keys(g.selected)) {
		if dep == g.root {
			continue
		}
		if !g.selected[dep].Loaded && !g.managed(dep) {
			pruned = append(pruned, dep)
			continue
		}
		if err := g.dependency(dep, sums); err != nil {
			g.problem(dep, err.Error())
		}
	}
	for _, dep := range pruned {
		for from := range g.verified {
			if slices.Contains(g.edges[from], dep) {
				if err := g.dependency(dep, sums); err != nil {
					g.problem(dep, err.Error())
				}
				break
			}
		}
	}
}

// Follow selected go.mod edges even through third-party intermediaries. For
// governed modules also verify the source archive and inspect imports without
// build-tag filtering, including generated and test files.
func (g *roleGraph) dependency(dep string, sums []byte) error {
	version := g.selected[dep].Version
	name, err := module.EscapePath(dep)
	if err != nil {
		return err
	}
	v, err := module.EscapeVersion(version)
	if err != nil {
		return err
	}
	raw, state, err := workspace.ReadFile(contractpin.CacheRoot(), "cache/download/"+name+"/@v/"+v+".mod", 8<<20)
	if err != nil || !state.Exists {
		return fmt.Errorf("离线缓存缺少可读的 go.mod")
	}
	f, parseErr := modfile.ParseLax("go.mod", raw, nil)
	if parseErr != nil || f.Module == nil || f.Module.Mod.Path != dep {
		return fmt.Errorf("离线缓存的 go.mod 无效或模块路径冲突")
	}
	g.addRequires(dep, f)
	if !g.managed(dep) {
		return nil
	}
	a, err := contractpin.LoadVersion(sums, dep, version)
	if err != nil {
		return err
	}
	if !bytes.Equal(a.Files["go.mod"], raw) {
		return fmt.Errorf("选版元数据与归档 go.mod 冲突")
	}
	if err := contractpin.VerifyGoMod(sums, dep, version, raw); err != nil {
		return err
	}
	if err := g.cfg.Roles.Selected(dep, version, a.Files); err != nil {
		return err
	}
	// A stale or conflicting catalog row must never supply a role, even
	// for a secondary diagnostic.
	g.verified[dep] = g.cfg.Roles[dep]
	for _, name := range slices.Sorted(maps.Keys(a.Files)) {
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, a.Files[name], parser.ImportsOnly)
		if err != nil {
			return fmt.Errorf("无法核验 %s 的导入", name)
		}
		for _, spec := range file.Imports {
			pkg, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fmt.Errorf("%s 导入路径无效", name)
			}
			g.addImport(dep, importSite{name, fset.PositionFor(spec.Path.Pos(), false).Line, pkg})
		}
	}
	return nil
}

// Preserve one shortest explanation per module. Follow explicit dependencies
// before considering the main module's redundant // indirect pins.
func (g *roleGraph) paths(start, trace string) map[string]string {
	paths := map[string]string{start: trace}
	queue := []string{start}
	visit := func(from string, deps []string) {
		for _, dep := range deps {
			if _, seen := paths[dep]; seen {
				continue
			}
			label := dep
			if v := g.selected[dep].Version; v != "" {
				label += "@" + v
			}
			paths[dep] = paths[from] + " -> " + label
			if dep != g.root {
				queue = append(queue, dep)
			}
		}
	}
	walk := func() {
		for len(queue) != 0 {
			from := queue[0]
			queue = queue[1:]
			visit(from, g.edges[from])
		}
	}
	walk()
	if start == g.root {
		visit(start, g.indirect)
		walk()
	}
	return paths
}

func (g *roleGraph) owner(dep string) manifest.ModuleRole {
	r := g.verified[dep]
	if r.Owner != "" {
		return g.cfg.Roles[r.Owner]
	}
	return r
}

func (g *roleGraph) forbidden(source, dep string) string {
	from, to := g.owner(source), g.owner(dep)
	if from.Kind != KindDomain {
		return ""
	}
	switch {
	case to.Kind == KindSystem:
		return "Domain 禁止依赖 System（角色清单 kind=system）"
	case from.Scope == "shared" && to.Scope == "product":
		return fmt.Sprintf("共享域禁止依赖产品专属域或契约（角色清单 scope=shared -> scope=product kind=%s）", g.verified[dep].Kind)
	case g.verified[dep].Kind == KindDomain:
		return "Domain 禁止依赖其他域实现（角色清单 kind=domain），请使用契约"
	}
	return ""
}

func (g *roleGraph) diagnostics() []Violation {
	vs := g.unresolved
	paths := g.paths(g.root, g.root)
	selected := slices.Sorted(maps.Keys(g.selected))
	for _, dep := range selected {
		trace := paths[dep]
		if trace == "" {
			if !g.managed(dep) && len(g.problems[dep]) == 0 {
				continue
			}
			trace = g.root + " 选中 " + dep + "@" + g.selected[dep].Version
			g.problem(dep, "无法还原选中模块的依赖路径")
		}
		for _, msg := range g.problems[dep] {
			vs = append(vs, Violation{File: g.file, Line: g.lines[dep], Msg: trace + ": " + msg})
		}
	}
	// A host is allowed to assemble domains. Each selected domain (including
	// its independently published contract) must still obey its own direction.
	governed := slices.Sorted(maps.Keys(g.verified))
	for _, source := range governed {
		if g.owner(source).Kind != KindDomain || paths[source] == "" {
			continue
		}
		reachable := paths
		if source != g.root {
			reachable = g.paths(source, paths[source])
		}
		for _, dep := range governed {
			if source == dep || reachable[dep] == "" {
				continue
			}
			if reason := g.forbidden(source, dep); reason != "" {
				vs = append(vs, Violation{File: g.file, Line: g.lines[dep], Msg: reachable[dep] + ": " + reason})
			}
		}
	}
	for _, site := range g.sites {
		dep := g.provider(site.pkg)
		if reason := g.forbidden(g.root, dep); reason != "" {
			vs = append(vs, Violation{File: site.file, Line: site.line, Msg: fmt.Sprintf("import %s %s（%s）", site.pkg, reason, paths[dep])})
		}
	}
	return vs
}
