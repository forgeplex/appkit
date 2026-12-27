package manifest

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/mod/module"
)

// ModuleRoles is supplied by the reviewer, independently of the candidate's
// package permissions. A role applies only to the listed module versions.
// A domain's independently versioned contract shares its owner's scope.
type ModuleRoles map[string]ModuleRole

type ModuleRole struct {
	Kind     string
	Scope    string
	Owner    string
	Versions []string
	Subjects []string // exact service identities of a System, independent of dependency pins
}

func ParseModuleRoles(data []byte, p *Project) (ModuleRoles, error) {
	var doc struct {
		Version int
		Project string
		Modules []struct {
			Path, Kind, Scope string
			Versions          []string
			ContractVersions  []string `yaml:"contractVersions"`
			Subjects          []string
		}
	}
	if err := Strict(data, &doc); err != nil {
		return nil, fmt.Errorf("模块角色清单: %w", err)
	}
	if doc.Version != 1 || doc.Project != p.Module {
		return nil, fmt.Errorf("模块角色清单需要 version: 1 和 project: %s", p.Module)
	}
	roles := ModuleRoles{}
	add := func(path string, r ModuleRole) error {
		if _, ok := roles[path]; ok {
			return fmt.Errorf("%s 角色重复或冲突", path)
		}
		seen := map[string]bool{}
		for _, v := range r.Versions {
			if seen[v] || module.CanonicalVersion(v) != v || module.Check(path, v) != nil {
				return fmt.Errorf("%s 版本无效或重复 %q", path, v)
			}
			seen[v] = true
		}
		roles[path] = r
		return nil
	}
	subjects := map[string]string{}
	for _, m := range doc.Modules {
		if module.CheckPath(m.Path) != nil || Under(m.Path, Framework) || p.nested(m.Path) == m.Path {
			return nil, fmt.Errorf("角色模块路径无效 %q，嵌套契约请使用所属项目的 contractVersions", m.Path)
		}
		switch m.Kind {
		case "domain", "contract":
			if m.Scope != "shared" && m.Scope != "product" {
				return nil, fmt.Errorf("%s 需要 scope: shared 或 product", m.Path)
			}
		case "system", "library":
			if m.Scope != "" {
				return nil, fmt.Errorf("%s 不适用 scope", m.Path)
			}
		default:
			return nil, fmt.Errorf("%s 未知角色 %q", m.Path, m.Kind)
		}
		if m.Subjects != nil && (m.Kind != "system" || len(m.Subjects) == 0) {
			return nil, fmt.Errorf("%s 的 subjects 仅允许在 system 下登记非空的宿主主体列表", m.Path)
		}
		for _, subject := range m.Subjects {
			if subject == "" || strings.ContainsAny(subject, "*?") || strings.IndexFunc(subject, unicode.IsSpace) >= 0 || strings.IndexFunc(subject, unicode.IsControl) >= 0 {
				return nil, fmt.Errorf("%s 的宿主主体必须为精确非空标识", m.Path)
			}
			if owner, ok := subjects[subject]; ok {
				return nil, fmt.Errorf("宿主主体 %q 在 %s 与 %s 重复或冲突", subject, owner, m.Path)
			}
			subjects[subject] = m.Path
		}
		// A subject-only System row cannot authorize a selected dependency:
		// Selected still requires the exact version in Versions.
		if len(m.Versions) == 0 && len(m.ContractVersions) == 0 && len(m.Subjects) == 0 && m.Path != p.Module {
			return nil, fmt.Errorf("%s 缺少版本", m.Path)
		}
		if err := add(m.Path, ModuleRole{Kind: m.Kind, Scope: m.Scope, Versions: m.Versions, Subjects: m.Subjects}); err != nil {
			return nil, err
		}
		if len(m.ContractVersions) > 0 {
			if m.Kind != "domain" && m.Kind != "system" {
				return nil, fmt.Errorf("%s 不能声明 contractVersions", m.Path)
			}
			if err := add(m.Path+"/contract", ModuleRole{Kind: "contract", Scope: m.Scope, Owner: m.Path, Versions: m.ContractVersions}); err != nil {
				return nil, err
			}
		}
	}
	if roles[p.Module].Kind != p.Kind {
		return nil, fmt.Errorf("%s 缺少项目角色或与 .appkit.yml kind: %s 冲突", p.Module, p.Kind)
	}
	for _, m := range p.Modules {
		if roles[m.Path].Kind != "domain" {
			return nil, fmt.Errorf("modules 中的 %s 须登记为 kind=domain", m.Path)
		}
	}
	if p.Contracts != "" && roles[p.Contracts].Kind != "contract" {
		return nil, fmt.Errorf("contracts 中的 %s 须登记为 kind=contract", p.Contracts)
	}
	return roles, nil
}

// Selected never falls back to a parent module, a repository name or a
// different release. A manifest in a selected archive must agree with the
// independent catalog, including when an SDK claims to be just a library.
func (roles ModuleRoles) Selected(path, version string, files map[string][]byte) error {
	r, ok := roles[path]
	if !ok {
		return fmt.Errorf("缺少模块角色")
	}
	if !slices.Contains(r.Versions, version) {
		return fmt.Errorf("角色清单未覆盖选中版本（登记版本 %s）", strings.Join(r.Versions, ", "))
	}
	if data, exists := files[".appkit.yml"]; exists {
		p, err := ParseV2(data)
		if err != nil {
			return fmt.Errorf("归档 .appkit.yml 无效: %w", err)
		}
		if p.Module != path || p.Kind != r.Kind {
			return fmt.Errorf("归档 .appkit.yml module=%s kind=%s 与清单 %s kind=%s 冲突", p.Module, p.Kind, path, r.Kind)
		}
	} else if r.Kind == "domain" || r.Kind == "system" {
		return fmt.Errorf("归档缺少 kind=%s 的 .appkit.yml", r.Kind)
	}
	return nil
}
