package assembly

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// scan enforces ownership, even for ignored build tags, aliases and files
// claiming to be generated. It is a source policy, not a Go execution sandbox.
func scan(dir string, m model, out map[string][]byte) ([]Problem, error) {
	p := m.Project
	var issues []Problem
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name != dir && (d.Name() == "vendor" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if _, owned := out[rel]; owned {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s: 受管项目不支持符号链接", rel)
		}
		if d.Name() == "go.mod" && rel != "go.mod" && !(p.Kind == "domain" && rel == "contract/go.mod") {
			issues = append(issues, Problem{rel, 1, "仅允许根模块和本域 contract/go.mod"})
		}
		if !p.Postgres && (strings.HasSuffix(rel, ".sql") || rel == "sqlc.yaml") {
			issues = append(issues, Problem{rel, 1, "组合仓库或无库域不持有 SQL，请放在获准的持久化域"})
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		src, _, err := workspace.ReadFile(dir, rel, maxFile)
		if err != nil {
			return err
		}
		issues = append(issues, inspectSource(m, rel, src)...)
		return nil
	})
	return issues, err
}

func inspectSource(m model, rel string, src []byte) []Problem {
	p := m.Project
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
	if err != nil {
		return []Problem{{rel, 1, err.Error()}}
	}
	var problems []Problem
	report := func(n ast.Node, message string) {
		problems = append(problems, Problem{rel, fset.PositionFor(n.Pos(), false).Line, message})
	}
	if f.Name.Name == "main" {
		report(f.Name, "禁止第二个 main，服务入口由 appkit gen app 唯一生成")
	}
	domain := p.Kind == "domain" && strings.HasPrefix(rel, "internal/"+p.Domain+"/")
	pg := p.Postgres && strings.HasPrefix(rel, "internal/postgres/") && !strings.HasPrefix(rel, "internal/postgres/schematool/")
	sqlc := pg && strings.HasPrefix(rel, "internal/postgres/sqlc/")
	contract := p.Kind == "domain" && strings.HasPrefix(rel, "contract/")
	roles := sourceRoles(m, rel)
	remote := p.HasRemotes() && rel == "internal/remote/provider.go"
	switch {
	case operationFile.MatchString(path.Base(rel)):
		report(f.Name, "过期或多余的操作生成物，请执行 appkit gen app")
	case !domain && !pg && !contract && !remote && !roles.adapter():
		report(f.Name, "受管目录禁止额外 Go 文件，路由、中间件和装配由 appkit gen app 管理")
	case ast.IsGenerated(f) && !contract && !sqlc:
		report(f.Name, "非受管文件的生成标记无效，请移除伪造生成头")
	}
	aliases := map[string]string{}
	for _, spec := range f.Imports {
		imp, _ := strconv.Unquote(spec.Path.Value)
		name := path.Base(imp)
		if imp == "github.com/jackc/pgx/v5" {
			name = "pgx"
		}
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "." {
			report(spec, "受管项目生产代码不接受点导入，请显式引用 "+imp)
		}
		aliases[name] = imp
		if contract || roles.supportsImport(imp) || roles.ports && manifest.Under(imp, p.Module+"/internal/module") || roles.exports && manifest.Under(imp, p.Module+"/internal/module") {
			continue
		}
		switch {
		case manifest.Under(imp, manifest.Framework+"/bootstrap"), manifest.Under(imp, manifest.Framework+"/httpserver"),
			manifest.Under(imp, manifest.Framework+"/job"), manifest.Under(imp, manifest.Framework+"/retention"),
			manifest.Under(imp, manifest.Framework+"/outbox"), manifest.Under(imp, manifest.Framework+"/idem"),
			manifest.Under(imp, manifest.Framework+"/pgmigrate"), imp == "net", manifest.Under(imp, "net/http"),
			manifest.Under(imp, "database/sql"), manifest.Under(imp, "github.com/jackc/pgx/v5/pgxpool"),
			imp == "github.com/jackc/pgx/v5/stdlib", !pg && manifest.Under(imp, manifest.Framework+"/pgtx"),
			imp == p.Module, manifest.Under(imp, p.Module+"/internal/module"), manifest.Under(imp, p.Module+"/internal/remote"):
			report(spec, "禁止手写启动、路由、中间件或连接池旁路 "+imp+"，请使用声明和生成的依赖")
		case manifest.Under(imp, manifest.Framework+"/cache/redis"), manifest.Under(imp, "github.com/redis/go-redis"):
			report(spec, "禁止在受管项目中手写缓存装配 "+imp)
		}
	}
	if roles.typed && pg && !sqlc {
		roles.trackExecutors(f, aliases)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncDecl:
			if roles.ports && x.Name.Name == "Register" {
				report(x.Name, "协议提供者不能另行 Register")
			}
			if x.Recv == nil && (x.Name.Name == "init" || x.Name.Name == "main") {
				report(x.Name, "禁止手写 "+x.Name.Name+"，入口由 appkit gen app 管理")
			}
		case *ast.SelectorExpr:
			if contract {
				return true
			}
			id, _ := x.X.(*ast.Ident)
			imp := ""
			if id != nil && id.Obj == nil {
				imp = aliases[id.Name]
			}
			if roles.typed && (imp == "net/http" && (x.Sel.Name == "Serve" || x.Sel.Name == "Server") || imp == "net" && strings.HasPrefix(x.Sel.Name, "Listen") || unsafeSelector(x.Sel.Name) || imp == "github.com/jackc/pgx/v5/pgxpool" && x.Sel.Name != "Pool") {
				report(x.Sel, "禁止手写 "+x.Sel.Name+"，入口和路由只能由生成器注册")
				return true
			}
			if restricted(p, imp, x.Sel.Name, pg, sqlc, remote) && !roles.supportsSelector(p, imp, x) {
				report(x.Sel, "禁止手写 "+x.Sel.Name+" 旁路，请使用生成的 Service、契约或受管 Store")
			}
		}
		return true
	})
	return problems
}

func restricted(p *manifest.Project, imp, sel string, pg, sqlc, remote bool) bool {
	switch imp {
	case manifest.Framework + "/cache":
		return sel == "New"
	case manifest.Framework:
		switch sel {
		case "New", "Start", "Run", "Registry", "Module", "ModuleFunc", "Middleware", "Remote", "RemoteNamed", "WithActor", "Option", "Security", "Bus", "Provide", "ProvideNamed", "ProvideContract", "ProvideContractNamed":
			return true
		}
		return strings.HasPrefix(sel, "Resolve") || strings.HasPrefix(sel, "MustResolve")
	case manifest.Framework + "/pgtx":
		return sel != "DB"
	case manifest.Framework + "/tx":
		switch sel {
		case "Value", "WithValue", "Strip", "Transactor":
			return true
		}
	case manifest.Framework + "/contract":
		return !remote && (strings.HasPrefix(sel, "New") || sel == "Call")
	case "github.com/jackc/pgx/v5", "github.com/jackc/pgx/v5/pgconn":
		return strings.HasPrefix(sel, "Connect") || strings.HasPrefix(sel, "NewConn") || sel == "Tx" && !sqlc
	}
	if p.ContractModule(imp) != "" && (strings.HasPrefix(sel, "NewClient") || strings.HasPrefix(sel, "NewSecureClient") || strings.HasPrefix(sel, "WrapService") || strings.HasPrefix(sel, "Client")) {
		return true
	}
	if pg && !sqlc {
		switch sel {
		case "Exec", "Query", "QueryRow", "Begin", "BeginTx", "WithTx", "SendBatch", "Commit", "Rollback", "CopyFrom":
			return true
		}
	}
	switch sel {
	case "ListenAndServe", "ListenAndServeTLS", "MountPublic", "MountPermission", "Mount", "ServeHTTP", "BuildHandlers":
		return true
	}
	return false
}
