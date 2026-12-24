package assembly

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/mod/modfile"
)

// scan enforces ownership, even for ignored build tags, aliases and files
// claiming to be generated. It is a source policy, not a Go execution sandbox.
func scan(dir string, m model, out map[string][]byte, portable bool) ([]Problem, error) {
	p := m.Project
	aggregates := make(map[string]string)
	issues, err := checkPrograms(dir, p)
	if err != nil {
		return nil, err
	}
	err = filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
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
		if p.Kind == "system" && nestedDeclaration(rel) {
			issues = append(issues, Problem{rel, 1, rootDeclarationHint})
		}
		if p.Kind == "system" && manifest.InNodeModules(rel) {
			if strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, ".sql") || d.Name() == "go.mod" || d.Name() == "go.work" || d.Name() == "sqlc.yaml" {
				return fmt.Errorf("%s: 前端依赖目录不能包含应用源码、Go 模块或 SQL", rel)
			}
			if d.Type()&fs.ModeSymlink != 0 && installedPackage(dir, rel) {
				return nil
			}
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s: 受管项目不支持符号链接", rel)
		}
		if d.Name() == "go.mod" && rel != "go.mod" && !((p.Kind == "domain" || m.Composition) && rel == "contract/go.mod") {
			if len(p.Targets) > 0 && (strings.HasPrefix(rel, "sdk/") || strings.HasPrefix(rel, "docs/")) {
				b, _, err := workspace.ReadFile(dir, rel, maxFile)
				if err != nil {
					return err
				}
				mod, e := modfile.Parse(rel, b, nil)
				if e != nil {
					return e
				}
				if mod.Module == nil || mod.Module.Mod.Path == p.Module || len(mod.Replace) > 0 {
					issues = append(issues, Problem{rel, 1, "独立交付物必须有自己的模块，不能使用 replace"})
				}
				for _, r := range mod.Require {
					if manifest.Under(r.Mod.Path, p.Module) || p.Managed(r.Mod.Path) {
						issues = append(issues, Problem{rel, 1, "独立交付物不能依赖框架或域实现"})
					}
				}
			} else {
				issues = append(issues, Problem{rel, 1, "仅允许根模块和本域 contract/go.mod"})
			}
		}
		if !p.Postgres && (strings.HasSuffix(rel, ".sql") && !slices.Contains(p.Adapters.SQL, path.Dir(rel)) || rel == "sqlc.yaml") {
			issues = append(issues, Problem{rel, 1, "组合仓库或无库域不持有 SQL，请放在获准的持久化域"})
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		src, _, err := workspace.ReadFile(dir, rel, maxFile)
		if err != nil {
			return err
		}
		if p.Kind == "domain" && strings.HasPrefix(rel, "internal/"+p.Domain+"/aggregate/") {
			key := path.Dir(rel) + "/aggregate.go"
			if aggregates[key] == "" || rel == key {
				aggregates[key] = rel
			}
		}
		issues = append(issues, inspectFile(m, rel, src, out[path.Dir(rel)+"/lifecycle.gen.go"] != nil, portable)...)
		return nil
	})
	for _, key := range slices.Sorted(maps.Keys(aggregates)) {
		if aggregates[key] != key {
			issues = append(issues, Problem{aggregates[key], 1, "缺少聚合构造入口 aggregate.go"})
		}
	}
	return issues, err
}

// installedPackage accepts only node_modules/pkg or node_modules/@scope/pkg.
// os.Root confines both metadata lookups to the checkout. WalkDir never
// descends through links. The independent boundary check still rejects links.
func installedPackage(dir, rel string) bool {
	parent, name := path.Split(rel)
	if strings.HasPrefix(name, "@") || name == "node_modules" {
		return false
	}
	parent = path.Clean(parent)
	if strings.HasPrefix(path.Base(parent), "@") {
		parent = path.Dir(parent)
	}
	if path.Base(parent) != "node_modules" {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Lstat(filepath.Join(rel, "package.json"))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	_, err = root.Lstat(filepath.Join(rel, "go.mod"))
	return os.IsNotExist(err)
}

func inspectSource(m model, rel string, src []byte) []Problem {
	return inspectFile(m, rel, src, false, false)
}
func inspectFile(m model, rel string, src []byte, hasLifecycle, portable bool) []Problem {
	p := m.Project
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
	if err != nil {
		if portable {
			// Parser messages may quote source tokens or a //line directive.
			return []Problem{{rel, 1, "Go 源码解析失败"}}
		}
		return []Problem{{rel, 1, err.Error()}}
	}
	var problems []Problem
	report := func(n ast.Node, message string) {
		problems = append(problems, Problem{rel, fset.PositionFor(n.Pos(), false).Line, message})
	}
	owner := p.Domain
	if p.Kind == "system" {
		owner = p.System
	}
	domain := owner != "" && strings.HasPrefix(rel, "internal/"+owner+"/")
	// File-backed test evidence is isolated from production imports.
	testEvidence := len(p.Targets) != 0 && manifest.Under(path.Dir(rel), testSupportDir(p))
	if len(p.Targets) != 0 {
		inspectSystem(m, rel, f, report)
		if !domain || len(problems) != 0 {
			return problems
		}
	}
	if f.Name.Name == "main" {
		report(f.Name, "禁止第二个 main，服务入口由 appkit gen app 唯一生成")
	}
	if domain && p.Kind == "domain" {
		inspectAggregate(rel, p.Domain, f, report)
		if hasLifecycle {
			inspectLifecycle(f, report)
		}
	}
	pg := p.Postgres && strings.HasPrefix(rel, "internal/postgres/")
	sqlc := pg && strings.HasPrefix(rel, "internal/postgres/sqlc/")
	contract := (p.Kind == "domain" || m.Composition) && strings.HasPrefix(rel, "contract/")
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
		display := imp
		if portable {
			display = "（已省略导入路径）"
		}
		if name == "." {
			report(spec, "受管项目生产代码不接受点导入，请显式引用 "+display)
		}
		aliases[name] = imp
		if manifest.Under(imp, manifest.Framework+"/apptest") {
			report(spec, "apptest 只能在测试文件使用")
		}
		// Analytical storage is a distinct query adapter. No PostgreSQL
		// handle, sqlc package or framework transactor may cross that boundary.
		if roles.analytics && (manifest.Under(imp, p.Module+"/internal/postgres") || manifest.Under(imp, "github.com/jackc/pgx") || manifest.Under(imp, manifest.Framework+"/tx")) ||
			!roles.analytics && manifest.Under(imp, "github.com/ClickHouse/clickhouse-go") {
			report(spec, "分析读取驱动只能出现在独立的 internal/postgres/analytics 包，不能接入 PostgreSQL")
		}
		// A public capability can bind only its matching wiring leaf. It
		// cannot import the server wiring package or a different capability.
		if roles.builtin && strings.Count(path.Dir(rel), "/") == 1 &&
			imp == p.Module+"/internal/module/"+path.Base(path.Dir(rel)) {
			continue
		}
		// The settings adapter is below internal/module. Referencing the
		// project root here would reverse the root -> module dependency.
		if roles.settings && imp == p.Module+"/internal/module" {
			continue
		}
		if domain && (imp == "os" && !testEvidence || imp == "io/ioutil" || imp == "syscall" || imp == "modernc.org/sqlite" || imp == "github.com/duckdb/duckdb-go/v2" || imp == manifest.Framework+"/localstore") {
			report(spec, "业务文件和数据库由宿主存储端口提供")
		}
		// RPC wiring grants a provider factory, not the storage capabilities
		// normally available to typed PostgreSQL ports.
		if m.HasRPC() && !p.Postgres && (manifest.Under(imp, "github.com/jackc/pgx") ||
			manifest.Under(imp, manifest.Framework+"/pgtx") || manifest.Under(imp, manifest.Framework+"/outbox") ||
			manifest.Under(imp, manifest.Framework+"/idem") || manifest.Under(imp, manifest.Framework+"/job")) {
			report(spec, "无库 RPC 域不能引入持久化适配器 "+display)
			continue
		}
		if contract || roles.builtin && imp == p.Module || roles.supportsImport(imp) || roles.ports && manifest.Under(imp, p.Module+"/internal/module") || roles.exports && manifest.Under(imp, p.Module+"/internal/module") {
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
			report(spec, "禁止手写启动、路由、中间件或连接池旁路 "+display+"，请使用声明和生成的依赖")
		case manifest.Under(imp, manifest.Framework+"/cache/redis"), manifest.Under(imp, "github.com/redis/go-redis"):
			report(spec, "禁止在受管项目中手写缓存装配 "+display)
		}
	}
	if roles.ports {
		roles.local = localBindings(f, aliases, p)
	}
	if roles.analytics {
		roles.reads = analyticalReads(f, aliases)
	}
	var nonSQL map[*ast.SelectorExpr]bool
	if !pg && !contract {
		nonSQL = nonDatabaseCalls(f)
	}
	if pg && !sqlc {
		roles.trackExecutors(f, aliases, p.Module+"/internal/"+p.Domain)
	}
	// sqlc.New is only valid on a scoped executor or the read-only
	// capability passed to a generated readView callback. Disallow aliases
	// of the constructor and direct pool arguments, including nested calls.
	allowedNew := map[*ast.SelectorExpr]bool{}
	if pg && !sqlc {
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) != 1 {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "New" {
				return true
			}
			switch arg := c.Args[0].(type) {
			case *ast.CallExpr:
				allowedNew[sel] = roles.boundCall(arg)
			case *ast.Ident:
				allowedNew[sel] = roles.executors[arg.Obj] || roles.views[arg.Obj]
			case *ast.SelectorExpr:
				allowedNew[sel] = (!roles.typed || m.Writes) && roles.receiver(arg, "Writer", "db") ||
					m.BatchCommands && roles.receiver(arg, "BatchWriter", "db")
			}
			return true
		})
	}
	// Record type positions before visiting their selectors. Go rejects
	// values in these positions, even when an import has been renamed.
	var optionTypes map[ast.Expr]bool
	if roles.settings {
		optionTypes = make(map[ast.Expr]bool)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GoStmt:
			if domain {
				report(x, "领域后台任务必须由宿主调度")
			}
		case *ast.Field:
			if roles.settings {
				optionTypes[x.Type] = true
			}
		case *ast.CompositeLit:
			if roles.settings {
				optionTypes[x.Type] = true
			}
		case *ast.FuncDecl:
			if roles.settings && x.Name.IsExported() && x.Name.Name != "Load" {
				report(x, "配置包仅允许导出 Load")
			}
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
			if domain && imp == "time" && (x.Sel.Name == "Tick" || x.Sel.Name == "NewTicker" || x.Sel.Name == "AfterFunc" || x.Sel.Name == "NewTimer" || x.Sel.Name == "After" || x.Sel.Name == "Sleep") {
				report(x, "领域后台任务必须由宿主调度")
			}
			if imp == manifest.Framework+"/audit" && (x.Sel.Name == "Advance" || x.Sel.Name == "Transition") {
				report(x.Sel, "状态持久化必须使用生成的 Writer 方法")
			}
			if domain && ((imp == "time" && (x.Sel.Name == "Now" || x.Sel.Name == "Since" || x.Sel.Name == "Until")) ||
				imp == "crypto/rand" || imp == "math/rand" || imp == "math/rand/v2" ||
				(imp == manifest.Framework+"/runtimeinput" && x.Sel.Name == "Fixture")) {
				report(x.Sel, "业务时间和随机值必须由 Service 的 s.inputs 提供，Fixture 仅供测试")
			}
			if roles.settings && imp == p.Module+"/internal/module" && !optionTypes[x] {
				report(x.Sel, "配置读取只能引用装配选项的字段类型和结构体字面量")
			}
			if imp == p.Module+"/internal/postgres/sqlc" && x.Sel.Name == "New" && !allowedNew[x] {
				report(x.Sel, "sqlc.New 只能绑定生成的 executor 或 readView")
			}
			if p.Kind == "domain" && p.ContractModule(imp) != "" && (x.Sel.Name == "NewHTTPHandler" || x.Sel.Name == "NewHTTPHandlerV2") {
				report(x.Sel, "单次调用契约的服务端只能由 internalRPC 生成")
			}
			if roles.ports && p.ContractModule(imp) != "" && strings.HasPrefix(x.Sel.Name, "WrapService") {
				report(x.Sel, "契约包装一律由 provides 生成")
			}
			if routeSelector(x.Sel.Name) {
				fix := domainMountFix
				if p.Kind == "system" {
					fix = systemMountFix
				}
				report(x.Sel, "禁止手写 "+x.Sel.Name+"。"+fix)
				return true
			}
			if roles.typed && (imp == manifest.Framework+"/idem" && roles.codec && x.Sel.Name != "HeaderKey" || roles.settings && (imp == manifest.Framework+"/bootstrap" && x.Sel.Name != "Deps" || imp == manifest.Framework || x.Sel.Name == "Pool" || x.Sel.Name == "Bus" || x.Sel.Name == "Exec" || x.Sel.Name == "Query" || x.Sel.Name == "QueryRow") || imp == "github.com/redis/go-redis/v9" && x.Sel.Name != "Client" ||
				imp == manifest.Framework+"/httpserver" && x.Sel.Name == "OpenLoopback" && !roles.builtin ||
				imp == p.Module && x.Sel.Name == "Module" ||
				imp == "net/http" && roles.exports && x.Sel.Name != "Client" ||
				imp == "net/http" && (x.Sel.Name == "Serve" || x.Sel.Name == "Server") || imp == "net" && strings.HasPrefix(x.Sel.Name, "Listen") || unsafeSelector(x.Sel.Name) || imp == "github.com/jackc/pgx/v5/pgxpool" && x.Sel.Name != "Pool") {
				report(x.Sel, "禁止手写 "+x.Sel.Name+"，入口和路由只能由生成器注册")
				return true
			}
			if roles.analytics && (x.Sel.Name == "Exec" || x.Sel.Name == "AsyncInsert" || x.Sel.Name == "PrepareBatch" || x.Sel.Name == "Begin" || x.Sel.Name == "BeginTx" || x.Sel.Name == "SendBatch") {
				report(x.Sel, "分析适配器只允许读取")
			}
			if restricted(p, imp, x.Sel.Name, pg, sqlc, remote) && !nonSQL[x] && !roles.supportsSelector(p, imp, x) {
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
		case "New", "Start", "Run", "Registry", "Module", "ModuleFunc", "Middleware", "DeclareHTTP", "HTTPBinding", "HTTPEntries", "SelectHTTP", "HTTPSelection", "ApplicationTasks", "ExposeContractRoutes", "ContractRoute", "ExposeOperations", "OperationBinding", "Remote", "RemoteNamed", "WithActor", "RunTenantCommand", "Option", "Security", "Bus", "Provide", "ProvideNamed", "ProvideContract", "ProvideContractNamed":
			return true
		}
		return registryFunction(sel)
	case manifest.Framework + "/pgtx":
		return sel != "DB"
	case manifest.Framework + "/tx":
		switch sel {
		case "Value", "With", "WithValue", "Strip", "Transactor":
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
	if !sqlc {
		switch sel {
		case "Acquire", "AcquireFunc", "AcquireAllIdle", "AcquireForBuild", "Exec", "Query", "QueryRow", "Begin", "BeginTx", "WithTx", "SendBatch", "Commit", "Rollback", "CopyFrom":
			return true
		}
	}
	switch sel {
	case "ListenAndServe", "ListenAndServeTLS", "ServeHTTP", "BuildHandlers":
		return true
	}
	return false
}
