// Package archcheck 实现 appkit check 的四类架构检查：
// go.mod 依赖清单、Go import 边界、SQL 跨 schema 引用、迁移文件序号。
//
// 约束依据见 docs/DESIGN.md §1/§4/§7：域仓库互不依赖、业务包零 infra、
// pgx/sqlc 只出现在 internal/postgres、transport 不抄近路、每域独占 schema。
package archcheck

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/mod/modfile"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
)

// Domain and System share the same mandatory declaration and assembly audit.
const (
	KindDomain = "domain"
	KindSystem = "system"
)

const forgeplexPrefix = "github.com/forgeplex/"

// Config 对应仓库根目录的 .appkit.yml。
type Config struct {
	Roles         manifest.ModuleRoles `yaml:"-"`
	Project       *manifest.Project    `yaml:"-"`
	Version       int                  `yaml:"version"`
	Kind          string               `yaml:"kind"`
	Domain        string               `yaml:"domain"`
	Module        string               `yaml:"module"`
	Contracts     string               `yaml:"contracts"`
	AllowRequires []string             `yaml:"allowRequires"`
}

// Violation 是一条违规。File 为相对仓库根目录的斜杠路径；
// Line 为 1 起始行号，文件级违规（如文件名不合规）为 0。
type Violation struct {
	ErrorCode *ErrorCodeDiagnostic
	File      string
	RuleID    string
	Line      int
	Msg       string
}

// String 输出 "file:line: 消息"；文件级违规行号记为 1，保持格式可被编辑器跳转。
func (v Violation) String() string {
	line := v.Line
	if line < 1 {
		line = 1
	}
	return fmt.Sprintf("%s:%d: %s", v.File, line, v.Msg)
}

// LoadConfig checks that the mandatory project declaration owns this module.
func LoadConfig(dir string) (*Config, error) {
	p := filepath.Join(dir, ".appkit.yml")
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: 未找到 .appkit.yml，请先在仓库根目录创建（appkit new 生成，或参照文档手写）", p)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: 读取失败: %v", p, err)
	}
	model, err := manifest.ParseV2(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if mod := modulePathFromGoMod(dir); mod != model.Module {
		return nil, fmt.Errorf("%s: module %q 与 go.mod %q 不一致", p, model.Module, mod)
	}
	return &Config{Version: 2, Kind: model.Kind, Module: model.Module, Domain: model.Domain, Contracts: model.Contracts, AllowRequires: model.AllowRequires, Project: model}, nil
}

func modulePathFromGoMod(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return ""
	}
	return modfile.ModulePath(data)
}

// Run 读取 .appkit.yml 后依次执行架构检查（依赖、目录拓扑、import 边界、
// SQL 跨 schema、迁移序号与 DDL 风险），返回全部违规。
// 组合项目同样校验受管入口、装配与模块依赖。
func Run(dir string) ([]Violation, error) {
	cfg, err := LoadConfig(dir)
	if err != nil {
		return nil, err
	}
	violations, _, err := RunWithAdvice(dir, cfg)
	return violations, err
}

// RunWithAdvice reports blocking rules and non-blocking recommendations separately.
func RunWithAdvice(dir string, cfg *Config) (violations, advice []Violation, err error) {
	var all []Violation
	record := func(id string, findings []Violation, hints ...Violation) {
		for _, v := range findings {
			v.RuleID = id
			all = append(all, v)
		}
		for _, v := range hints {
			v.RuleID = id
			advice = append(advice, v)
		}
	}
	var hints []Violation
	if cfg == nil || cfg.Project == nil || cfg.Version != 2 {
		return nil, nil, &CheckError{Declaration, fmt.Errorf("需要 version: 2 项目声明")}
	}
	report, err := assembly.Inspect(dir, cfg.Project)
	if err != nil {
		return nil, nil, &CheckError{Assembly, fmt.Errorf("受管装配: %w", err)}
	}
	for _, v := range report.Problems {
		all = append(all, Violation{RuleID: Assembly, File: v.File, Line: v.Line, Msg: v.Message})
	}
	vs, err := CheckRequires(dir, cfg)
	if err != nil {
		return nil, nil, &CheckError{Requires, err}
	}
	record(Requires, vs)
	vs, err = checkLayout(dir, cfg, report.Files)
	if err != nil {
		return nil, nil, &CheckError{Layout, err}
	}
	record(Layout, vs)
	record(UseCases, checkUseCases(dir, cfg.Project.Name(), report.UseCases))
	var imports []importSite
	var visit func(importSite)
	if cfg.Roles != nil {
		visit = func(site importSite) { imports = append(imports, site) }
	}
	vs, err = checkImports(dir, cfg, visit, report.Files)
	if err != nil {
		return nil, nil, &CheckError{Imports, err}
	}
	for _, v := range vs {
		if v.RuleID == "" {
			v.RuleID = Imports
		}
		all = append(all, v)
	}
	if cfg.Roles != nil {
		record(ModuleBoundary, checkModuleRoles(dir, cfg, imports))
	}
	if cfg.Kind == KindDomain {
		vs, err := CheckSQL(dir, cfg)
		if err != nil {
			return nil, nil, &CheckError{SQL, err}
		}
		record(SQL, vs)
		vs, err = checkQueries(dir, &hints)
		if err != nil {
			return nil, nil, &CheckError{Queries, err}
		}
		record(Queries, vs, hints...)
		hints = nil
		business := newBusinessSources()
		subjects := business.hostSubjects(cfg)
		findings, sourceHints, err := checkDomainSources(dir, cfg, business, report.LocalServiceRequiresConform)
		if err != nil {
			return nil, nil, &CheckError{Sources, err}
		}
		record(Sources, findings, sourceHints...)
		if len(subjects) != 0 {
			record(HostIdentity, business.checkHostIdentity(cfg.Module, subjects))
		}
		codes := business.checkErrorCodes(cfg.Module, report.ErrorDeclarations)
		blocking, notices := business.applyErrorPolicy(dir, cfg.Project, codes, len(report.ErrorDeclarations) != 0)
		record(ErrorCodes, blocking, notices...)
	}
	vs, err = CheckMigrations(dir)
	if err != nil {
		return nil, nil, &CheckError{Migrations, err}
	}
	record(Migrations, vs)
	var tenant *tenantDDL
	if cfg.Project != nil && cfg.Project.Tenant {
		tenant = &tenantDDL{schema: cfg.Project.Domain, tables: make(map[string]*tenantTable), shared: cfg.Project.SharedTables, children: cfg.Project.TenantChildren}
	} else if cfg.Project != nil && cfg.Kind == KindDomain && len(cfg.Project.SharedTables) > 0 {
		record(SharedTables, nil, Violation{
			File: ".appkit.yml",
			Line: 1,
			Msg:  "[shared-tables] 非租户域声明 sharedTables 仍会触发租户 RLS 全表豁免校验；若不需要租户表隔离校验，请移除 sharedTables 并通过 db/access.yaml 启用启动期低权限角色校验",
		})
	}
	vs, err = checkMigrationDDL(dir, &hints, tenant)
	if err != nil {
		return nil, nil, &CheckError{DDL, err}
	}
	record(DDL, vs, hints...)
	hints = nil
	vs, err = CheckConfigs(dir)
	if err != nil {
		return nil, nil, &CheckError{ConfigFiles, err}
	}
	record(ConfigFiles, vs)
	vs, err = checkRouteDocs(dir, &hints, report.Adapters...)
	if err != nil {
		return nil, nil, &CheckError{RouteDocs, err}
	}
	record(RouteDocs, vs, hints...)
	return all, advice, nil
}
