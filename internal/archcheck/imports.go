package archcheck

import (
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

// CheckImports 用 go/parser（ImportsOnly）扫描全部 .go 文件的 import 边界。
// v2 的契约源码与测试均检查实现隔离，其他测试仅检查跨仓依赖。v1 保留原有行为。
func CheckImports(dir string, cfg *Config) ([]Violation, error) {
	return checkImports(dir, cfg, nil, nil)
}

type importSite struct {
	file string
	line int
	pkg  string
}

func checkImports(dir string, cfg *Config, visit func(importSite), owned map[string][]byte) ([]Violation, error) {
	var vs []Violation
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != dir && (name == "vendor" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || cfg.Project == nil && strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		fvs, err := checkFileImports(path, filepath.ToSlash(rel), cfg, visit, owned)
		if err != nil {
			return err
		}
		vs = append(vs, fvs...)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("扫描 %s 下的 Go 源码失败: %v", dir, err)
	}
	return vs, nil
}

// fileLoc 是一个源文件在仓库结构中的位置分类。
type fileLoc struct {
	inDomain    bool // internal/<domain>/**：业务包
	pgxExempt   bool // internal/postgres/**、cmd/**、internal/module/**（wiring 放行）
	inTransport bool // HTTP 和 Inbox 适配器
	inContract  bool // contract/**：嵌套契约子模块
}

func classify(rel string, cfg *Config) fileLoc {
	var l fileLoc
	if cfg.Kind == KindDomain && cfg.Domain != "" {
		l.inDomain = underDir(rel, "internal/"+cfg.Domain)
	}
	if cfg.Kind == KindSystem && cfg.Project != nil {
		l.inDomain = underDir(rel, "internal/"+cfg.Project.System)
	}
	l.pgxExempt = underDir(rel, "internal/postgres") || underDir(rel, "cmd") || underDir(rel, "internal/module")
	if cfg.Project != nil && len(cfg.Project.Targets) > 0 {
		d := path.Dir(rel)
		l.pgxExempt = l.pgxExempt || slices.Contains(cfg.Project.Adapters.Storage, d) || slices.Contains(cfg.Project.Adapters.Composition, d)
	}
	l.inTransport = underDir(rel, "gen/http") || underDir(rel, "gen/inbox") || underDir(rel, "internal/http") || underDir(rel, "internal/inbox")
	l.inContract = underDir(rel, "contract")
	return l
}

// underDir 判断相对路径 rel 是否位于目录 d 之下。
func underDir(rel, d string) bool { return strings.HasPrefix(rel, d+"/") }

// underPkg 判断 import 路径 imp 是否为包 pkg 本身或其子包。
func underPkg(imp, pkg string) bool { return imp == pkg || strings.HasPrefix(imp, pkg+"/") }

// isNestedContractImport reports whether imp refers to a nested contract submodule
// or a subpackage beneath it ("github.com/forgeplex/<repo>/contract[/...]").
func isNestedContractImport(imp string) bool {
	if !strings.HasPrefix(imp, forgeplexPrefix) {
		return false
	}
	rest := strings.TrimPrefix(imp, forgeplexPrefix)
	parts := strings.Split(rest, "/")
	return len(parts) >= 2 && parts[0] != "" && parts[0] != "appkit" && parts[1] == "contract"
}

func checkFileImports(path, rel string, cfg *Config, visit func(importSite), owned map[string][]byte) ([]Violation, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if err != nil {
		return []Violation{parseErrViolation(rel, err)}, nil
	}
	loc := classify(rel, cfg)
	var vs []Violation
	if owned != nil && cfg.Project != nil {
		vs = checkSurface(path, rel, cfg.Project, owned, fset, f)
	}
	for _, spec := range f.Imports {
		imp, uerr := strconv.Unquote(spec.Path.Value)
		if uerr != nil {
			continue
		}
		if visit != nil {
			visit(importSite{rel, fset.PositionFor(spec.Path.Pos(), false).Line, imp})
		}
		// 先检查文件所在层。即便项目可导入自身实现，contract/ 也不能反向引用它。
		msg := ""
		if loc.inContract || !strings.HasSuffix(rel, "_test.go") {
			msg = importViolation(imp, loc, cfg)
		}
		if msg == "" && cfg.Project != nil && !cfg.Project.AllowsImport(imp) {
			msg = fmt.Sprintf("禁止 import %s，请移除兄弟域实现依赖，或在 .appkit.yml packages 中声明获准的完整契约包路径", imp)
		}
		if msg == "" && cfg.Project != nil && !strings.HasSuffix(rel, "_test.go") {
			msg = checkTechnicalImport(imp, loc, cfg.Project)
		}
		if msg != "" {
			vs = append(vs, Violation{File: rel, Line: fset.PositionFor(spec.Path.Pos(), false).Line, Msg: msg})
		}
	}
	return vs, nil
}

// importViolation 按序检查单条 import，命中第一条规则即返回（每条 import 至多报一次）。
func importViolation(imp string, loc fileLoc, cfg *Config) string {
	mod := cfg.Module
	// 规则 0：嵌套契约子模块不得反向依赖根域实现或重型 infra。
	if loc.inContract {
		if mod != "" && underPkg(imp, mod) && !underPkg(imp, mod+"/contract") {
			return fmt.Sprintf("contract/ 子模块禁止反向 import 根域模块 %s（避免与实现耦合/循环依赖）", imp)
		}
		if strings.HasPrefix(imp, "github.com/jackc/pgx") || strings.HasPrefix(imp, "github.com/gin-gonic/") {
			return fmt.Sprintf("contract/ 子模块禁止 import %s（契约子模块须零 infra 依赖）", imp)
		}
	}
	// 规则 1：业务包零 infra，且不得反向依赖 transport / 直连 postgres。
	if loc.inDomain {
		name := cfg.Domain
		if cfg.Kind == KindSystem && cfg.Project != nil {
			name = cfg.Project.System
			if underPkg(imp, mod) && !underPkg(imp, mod+"/internal/"+name) && !underPkg(imp, mod+"/contract") && imp != mod+"/gen/dto" {
				return fmt.Sprintf("组合业务禁止反向引用系统实现 %s", imp)
			}
		}
		switch {
		case strings.HasPrefix(imp, "github.com/jackc/pgx"),
			strings.HasPrefix(imp, "github.com/gin-gonic/"),
			imp == "net/http", strings.HasPrefix(imp, "net/http/"),
			underPkg(imp, mod+"/internal/postgres"),
			underPkg(imp, mod+"/gen/http"), underPkg(imp, mod+"/gen/inbox"), underPkg(imp, mod+"/internal/http"),
			underPkg(imp, mod+"/internal/inbox"):
			return fmt.Sprintf("internal/%s 禁止 import %s（业务包零 infra，且不得反向依赖 transport）", name, imp)
		}
	}
	// 规则 2/3：pgx 与 sqlc 生成物只允许出现在 internal/postgres（cmd/、internal/module 放行 wiring）。
	if !loc.pgxExempt {
		if strings.HasPrefix(imp, "github.com/jackc/pgx") {
			return fmt.Sprintf("import %s：pgx 只允许出现在 internal/postgres（cmd/、internal/module 例外）", imp)
		}
		if mod != "" && underPkg(imp, mod+"/internal/postgres/sqlc") {
			return fmt.Sprintf("import %s：sqlc 生成物只允许被 internal/postgres 使用（cmd/、internal/module 例外）", imp)
		}
	}
	// 规则 4：transport 不得绕过业务包直连 postgres。
	if loc.inTransport && mod != "" && underPkg(imp, mod+"/internal/postgres") {
		return fmt.Sprintf("import %s：HTTP、Inbox 禁止 import internal/postgres（transport 必须走业务包接口）", imp)
	}
	// 规则 5：全仓禁 import 其他 forgeplex 域 module（require 铁律的 import 层复查）。
	if cfg.Project == nil && cfg.Kind == KindDomain && strings.HasPrefix(imp, forgeplexPrefix) {
		if underPkg(imp, mod) || underPkg(imp, "github.com/forgeplex/appkit") ||
			(cfg.Contracts != "" && underPkg(imp, cfg.Contracts)) ||
			isNestedContractImport(imp) {
			return ""
		}
		for _, m := range cfg.AllowRequires {
			if underPkg(imp, m) {
				return ""
			}
		}
		return fmt.Sprintf("禁止 import 其他 forgeplex 域 module（%s）；跨域调用请依赖 contracts", imp)
	}
	return ""
}

// parseErrViolation 把 Go 源码解析错误转成带位置的违规，不中断整体扫描。
func parseErrViolation(rel string, err error) Violation {
	if el, ok := err.(scanner.ErrorList); ok && len(el) > 0 {
		return Violation{File: rel, Line: el[0].Pos.Line, Msg: "Go 源文件解析失败: " + el[0].Msg}
	}
	return Violation{File: rel, Line: 1, Msg: "Go 源文件解析失败: " + err.Error()}
}

// Approval is a property of the protected declaration diff. A matching
// declaration here only establishes local eligibility for that exact package.
func checkTechnicalImport(imp string, loc fileLoc, p *manifest.Project) string {
	if loc.inDomain {
		for _, driver := range []string{"database/sql", "net", "os/exec", manifest.Framework + "/pgtx", manifest.Framework + "/pgmigrate", manifest.Framework + "/cache/redis", "github.com/redis/go-redis"} {
			if underPkg(imp, driver) && imp != "net/url" && imp != "net/netip" && imp != "net/mail" {
				return fmt.Sprintf("业务包禁止直接依赖 %s，请通过受管适配器调用", imp)
			}
		}
	}
	first, _, _ := strings.Cut(imp, "/")
	if !strings.Contains(first, ".") || underPkg(imp, p.Module) || underPkg(imp, manifest.Framework) || p.ContractModule(imp) != "" {
		return ""
	}
	for _, m := range p.Modules {
		if imp == m.Path || strings.HasPrefix(imp, m.Path+"/builtin/") {
			return ""
		}
	}
	if loc.pgxExempt && underPkg(imp, "github.com/jackc/pgx/v5") {
		return ""
	}
	if imp == "github.com/google/uuid" || imp == "github.com/shopspring/decimal" {
		return ""
	}
	if (p.Managed(imp) || (!loc.inDomain && !loc.inContract)) && slices.Contains(p.Libraries, imp) {
		return ""
	}
	return fmt.Sprintf("未获准的技术依赖 %s，请把 SDK 放在适配器中并通过 libraries 登记精确包路径", imp)
}
