package doctor

import (
	"debug/buildinfo"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"

	"github.com/forgeplex/appkit/internal/frameworkpin"
)

// ModulesReport deliberately contains roles and versions only. Paths, module
// names, subprocess output and credentials must never reach either renderer.
type ModulesReport struct {
	Modules []Selection `json:"modules"`
	Tools   []Tool      `json:"tools"`
}

type Selection struct {
	Module      string `json:"module"`
	Mode        string `json:"mode"`
	Dependency  string `json:"dependency"`
	Declared    string `json:"declared"`
	Indirect    bool   `json:"indirect,omitempty"`
	Selected    string `json:"selected"`
	Source      string `json:"source"`
	Replacement string `json:"replacement,omitempty"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	Fix         string `json:"fix,omitempty"`
}

type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Source  string `json:"source"`
	Status  string `json:"status"`
	Detail  string `json:"detail"`
}

// CheckModules reports Go's build list, not package reachability or whether a
// project builds. Use the real CLI version, never the project's require line.
func CheckModules(dir, framework, cliVersion string) ModulesReport {
	report := ModulesReport{Tools: []Tool{
		tool("appkit", cliVersion, "buildinfo", "当前进程"),
		lintTool(framework),
	}}
	for _, role := range []string{"root", "contract"} {
		where := dir
		if role == "contract" {
			where = filepath.Join(dir, "contract")
		}
		b, err := os.ReadFile(filepath.Join(where, "go.mod"))
		if role == "contract" && os.IsNotExist(err) {
			continue
		}
		m, parseErr := modfile.Parse("go.mod", b, nil)
		if err != nil || parseErr != nil || m.Module == nil {
			report.Modules = append(report.Modules, Selection{
				Module: role, Mode: "standalone", Dependency: "appkit", Source: "unknown",
				Status: "unknown", Detail: "无法读取或解析 go.mod",
				Fix: "在对应目录用 GOWORK=off go mod edit -json 核对模块声明",
			})
			continue
		}
		report.inspect(where, role, framework, m)
	}
	return report
}

func (r *ModulesReport) inspect(dir, role, framework string, m *modfile.File) {
	env := moduleEnv(dir)
	alone := resolveModules(dir, m, env.Cache, "")
	graphs := []moduleGraph{alone}
	if env.Work != "" && env.Work != "off" {
		graphs = append(graphs, resolveModules(dir, m, env.Cache, env.Work))
	}
	for _, dep := range frameworkpin.Paths(framework) {
		row := Selection{Module: role, Dependency: frameworkpin.Role(framework, dep)}
		for _, req := range m.Require {
			if req.Mod.Path == dep {
				row.Declared, row.Indirect = req.Mod.Version, req.Indirect
			}
		}
		// An optional dependency of a sibling workspace member is not
		// evidence that this module uses it.
		if dep != framework && row.Declared == "" && alone.modules[dep] == nil {
			continue
		}
		var standalone Selection
		for _, graph := range graphs {
			result := row.resolve(dep, graph)
			if graph.mode == "standalone" {
				standalone = result
			} else {
				result.compareWorkspace(standalone)
			}
			kit := graph.version(framework)
			if dep != framework {
				if selected := graph.version(dep); kit != "" && selected != "" && kit != selected {
					result.Status = "different"
					result.Detail += "，子模块版本与同一构建的 AppKit " + kit + " 不同"
					result.Fix = "核对所需子模块版本和对应的发布标签"
				}
			} else if role == "root" && graph.mode == "standalone" {
				r.compareTools(framework, kit)
			}
			r.Modules = append(r.Modules, result)
		}
	}
}

// A module can enter the workspace graph solely through a sibling. Compare
// the two selections even when this member has no direct require line.
func (s *Selection) compareWorkspace(standalone Selection) {
	if s.Status == "unknown" || standalone.Status == "unknown" {
		return
	}
	switch {
	case standalone.Source == "absent" && s.Source != "absent":
		s.Detail += "，仅工作区合并图选中，不能据此判断当前成员直接使用"
	case standalone.Source != "absent" && s.Source == "absent":
		s.Detail += "，独立构建已选择，工作区未选择"
	case standalone.Selected != s.Selected || standalone.Source != s.Source || standalone.Replacement != s.Replacement:
		s.Detail += "，工作区与此成员的独立选择不同"
	default:
		return
	}
	s.Status = "different"
	if s.Fix == "" {
		s.Fix = "核对 go.work 成员及其模块图，与 GOWORK=off 的结果对照"
	}
}

// Do not compare a fork or local checkout against release tags from a
// different module. A same-path replacement has its own effective version.
func (g moduleGraph) version(path string) string {
	m := g.modules[path]
	if g.problem != "" || m == nil {
		return ""
	}
	if m.Replace != nil {
		if m.Replace.Path != path {
			return ""
		}
		return m.Replace.Version
	}
	return m.Version
}

func (r *ModulesReport) compareTools(framework, version string) {
	build, _ := debug.ReadBuildInfo()
	for i := range r.Tools {
		t := &r.Tools[i]
		switch {
		case t.Version == "":
			continue
		case version == "" || t.Name == "appkit" && (build == nil || build.Main.Path != framework):
			t.Detail += "，没有可比的同源根模块版本"
		case t.Version != version:
			t.Status = "different"
			t.Detail += "，与独立根模块选择的 AppKit " + version + " 不同，请核对工具来源"
		default:
			t.Detail += "，与独立根模块选择的 AppKit 版本一致"
		}
	}
}

func (s Selection) resolve(path string, graph moduleGraph) Selection {
	s.Mode, s.Status, s.Source = graph.mode, "ok", "module"
	if graph.problem != "" {
		s.Status, s.Source, s.Detail, s.Fix = "unknown", "unknown", graph.problem, graph.fix
		return s
	}
	v := graph.modules[path]
	if v == nil {
		s.Source, s.Detail = "absent", "Go 模块图未选择此依赖"
		if s.Declared != "" {
			s.Status = "different"
			s.Fix = "核对 go.mod 的 exclude、require 及 go list -m all 的实际选择"
		} else {
			s.Fix = "如框架使用自定义模块路径，请用 doctor -modules -module 指定"
		}
		return s
	}
	s.Selected = v.Version
	switch {
	case v.Main && graph.mode == "workspace":
		s.Source, s.Status, s.Detail = "workspace", "different", "go.work use 选择本地源码，不对应已发布版本"
		s.Fix = "对照 standalone 行，独立构建使用 GOWORK=off"
	case v.Main:
		s.Source, s.Detail = "main", "当前模块自身"
	case v.Replace != nil:
		s.Status, s.Source = "different", "local-replace"
		origin := "go.mod"
		for _, replace := range graph.workReplaces {
			if replace.Old.Path == path && (replace.Old.Version == "" || replace.Old.Version == s.Selected) {
				origin = "go.work"
			}
		}
		s.Detail = origin + " replace 指向本地目录"
		if v.Replace.Version != "" {
			s.Source, s.Replacement = "version-replace", v.Replace.Version
			s.Detail = origin + " replace 指向指定模块版本"
		}
		if s.Declared != "" && s.Selected != s.Declared {
			s.Detail += "，Go MVS 选择与声明不同"
		}
		s.Fix = "核对替换来源及独立构建的版本"
	case s.Declared == "":
		s.Detail = "由依赖图引入，当前 go.mod 没有直接声明"
	case s.Selected != s.Declared:
		s.Status, s.Detail = "different", "Go MVS 选择与声明不同"
		if s.Mode == "workspace" {
			s.Detail += "，工作区合并各成员依赖图"
		}
		s.Fix = "用 go mod graph 核对引入该版本的依赖边及排除项"
	default:
		s.Detail = "Go 选择与声明一致"
	}
	return s
}

func tool(name, version, source, label string) Tool {
	t := Tool{Name: name, Version: version, Source: source, Status: "ok", Detail: label}
	if version == "" || module.CanonicalVersion(version) != version {
		t.Status, t.Version = "unknown", ""
		t.Detail += "，无法确定发布版本，可用 go version -m 核对二进制"
	}
	return t
}

// Never run a binary found on PATH. A Makefile pin or a go run @version is
// not evidence about the installed binary (or vice versa).
func lintTool(framework string) Tool {
	var version string
	if file, err := exec.LookPath("appkit-lint"); err == nil {
		if b, err := buildinfo.ReadFile(file); err == nil {
			version = lintVersion(framework, b)
		}
	}
	return tool("appkit-lint", version, "PATH", "仅核对 PATH 中可识别的工具，不推断 CI 或 go run 的版本")
}

func lintVersion(framework string, b *debug.BuildInfo) string {
	if b.Path == framework+"/lint/cmd/appkit-lint" && b.Main.Path == framework+"/lint" && b.Main.Replace == nil {
		return b.Main.Version
	}
	return ""
}

func (r ModulesReport) WriteText(w io.Writer) error {
	for _, row := range r.Modules {
		declared := valueOr(row.Declared, "-")
		if row.Indirect {
			declared += " (indirect)"
		}
		if _, err := fmt.Fprintf(w, "%s %s %s [%s] go.mod=%s Go=%s 来源=%s %s\n",
			row.Module, row.Mode, row.Dependency, row.Status, declared, valueOr(row.Selected, "-"),
			strings.TrimSpace(row.Source+" "+row.Replacement), strings.TrimSpace(row.Detail+" "+row.Fix)); err != nil {
			return err
		}
	}
	for _, t := range r.Tools {
		if _, err := fmt.Fprintf(w, "%s [%s] %s %s %s\n", t.Name, t.Status, t.Source, valueOr(t.Version, "-"), t.Detail); err != nil {
			return err
		}
	}
	return nil
}

// RequireVersion checks the module graphs only. Tools have independent
// provenance and remain diagnostic, e.g. when replaying with a newer CLI.
func (r *ModulesReport) RequireVersion(target string) bool {
	ok := len(r.Modules) > 0
	for i := range r.Modules {
		row := &r.Modules[i]
		if row.Status == "ok" && (row.Source != "module" || row.Selected != target) {
			row.Status = "different"
			row.Detail += "，未选中目标版本 " + target
			row.Fix = "检查构建图中的 AppKit 版本和来源"
		}
		if row.Status != "ok" {
			ok = false
		}
	}
	return ok
}
