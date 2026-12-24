package assembly

import (
	"fmt"
	"go/ast"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

const deploymentFile = "internal/assembly/deployment.gen.go"

// retireTargets removes only intact, path-bound generated target and adapter
// files. A handwritten file is never a deletion request.
func retireTargets(dir string, p *manifest.Project, out map[string][]byte, reads *driftReads) error {
	candidate := func(name string) error {
		if _, ok := out[name]; ok {
			return nil
		}
		b, state, err := workspace.ReadFile(dir, name, maxFile)
		if err != nil {
			if reads == nil {
				return err
			}
			reads.record(name, err)
			// Skip the unreadable path in the source-policy scan as well.
			out[name] = nil
		} else if state.Exists && intact(name, b) {
			out[name] = nil
		}
		return nil
	}
	// A removed transport grant no longer names its directory. Look for the
	// two reserved basenames only in this module, without following links.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || manifest.InNodeModules(d.Name()) || name == "sdk" || name == "docs" {
				return fs.SkipDir
			}
			if _, err := root.Lstat(name + "/go.mod"); err == nil {
				return fs.SkipDir
			} else if !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		if d.Type().IsRegular() && path.Dir(name) != "." && (d.Name() == embeddedTargetFile || d.Name() == adapterFile) {
			return candidate(name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := candidate(deploymentFile); err != nil {
		return err
	}
	entries, err := reads.outputDir(dir, "cmd")
	if err != nil {
		return err
	}
	for _, d := range entries {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") || d.Name() == "internal" {
			continue
		}
		if err := candidate("cmd/" + d.Name() + "/main.go"); err != nil {
			return err
		}
	}
	return nil
}

// Each operation has exactly one package-local binding. The Go compiler
// verifies the actual callback signature against the generated invocation.
func systemBindings(p *manifest.Project, rel string, f *ast.File, report func(ast.Node, string)) {
	t, isTarget := p.TargetIn(path.Dir(rel))
	program := isTarget && path.Base(rel) == "program.go"
	if f.Name.Name == "main" && !isTarget {
		report(f.Name, "禁止额外 main 包，入口必须在 targets 中声明")
	}
	if isTarget && f.Name.Name != "main" {
		report(f.Name, "命令必须属于 main 包")
	}
	// This cross-file identifier belongs to generated main.go. Reject
	// references (including aliases) that could install the same chain twice.
	if len(t.Middleware) > 0 || t.HTTP != "" || len(t.Handlers) > 0 || p.IsHTTPAssembly(path.Dir(rel)) {
		for _, id := range f.Unresolved {
			if id.Name == "withTargetBindings" || id.Name == "withTargetHandlers" || id.Name == "targetProtocols" {
				report(id, id.Name+" 只能由生成入口和测试调用")
			}
		}
	}
	if slices.Contains(p.Adapters.Transport, path.Dir(rel)) {
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && generatedRegistration(id.Name) {
				report(id, "路由由 AppKit 自动装配。移除手动注册，在 http/*.appkit 声明接口，在 targets[].handlers 选择适配器并提供 NewHandler，执行 appkit gen app")
			}
			return true
		})
	}
	required := map[string]bool{}
	if program {
		if t.Mode == "postgres" {
			required["options"] = true
			if t.Tasks {
				required["task"] = true
			}
		} else {
			required["execute"] = true
		}
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		name := fn.Name.Name
		if name == "main" || name == "init" {
			report(fn.Name, "禁止手写 "+name+"，入口由 appkit gen app 管理")
		}
		if isTarget && (name == "options" || name == "execute" || name == "task") {
			if !required[name] || fn.Body == nil {
				report(fn.Name, "命令装配函数必须与目标模式一致并且只在 program.go 定义一次")
			}
			delete(required, name)
		}
	}
	for _, name := range []string{"options", "task", "execute"} {
		if required[name] {
			report(f.Name, "缺少目标装配函数 "+name)
		}
	}
}

// Support packages live below the same business root and have no adapter
// privileges. Only _test.go files (not part of the production scan) may
// import them. In particular the host cannot install a test helper.
func testSupportDir(p *manifest.Project) string { return "internal/" + p.System + "/testsupport" }

func inspectSystem(m model, rel string, f *ast.File, report func(ast.Node, string)) {
	p := m.Project
	systemBindings(p, rel, f, report)
	dir := path.Dir(rel)
	target, command := p.TargetIn(dir)
	compose := command && target.Mode != "command" || slices.Contains(p.Adapters.Composition, dir)
	storage := slices.Contains(p.Adapters.Storage, dir)
	transport := slices.Contains(p.Adapters.Transport, dir)
	aliases := map[string]string{}
	// The old protocol selector was exported as <Service>HTTP. Match the
	// declared adapter and service, not unrelated functions ending in HTTP.
	protocolOption := func(pkg, name string) bool {
		if pkg == "" || !strings.HasSuffix(name, "HTTP") {
			return false
		}
		for _, route := range m.packages.adapters[pkg].Routes {
			if route.Expose != "" && name == route.Service+"HTTP" {
				return true
			}
		}
		return false
	}
	const moveOption = "删除手写协议选择，在目标的 handlers 中选择 @expose 适配器并指定 surface，执行 appkit gen app"
	if transport {
		for _, id := range f.Unresolved {
			if protocolOption(dir, id.Name) {
				report(id, moveOption)
			}
		}
	}
	for _, s := range f.Imports {
		imp, _ := strconv.Unquote(s.Path.Value)
		name := path.Base(imp)
		if rel, local := strings.CutPrefix(imp, p.Module+"/"); local {
			if pkg := m.packages.adapters[rel].Package; pkg != "" {
				name = pkg
			}
		}
		if imp == "github.com/jackc/pgx/v5" {
			name = "pgx"
		}
		if s.Name != nil {
			name = s.Name.Name
		}
		if manifest.Under(imp, p.Module+"/"+testSupportDir(p)) {
			report(s, "测试辅助包仅允许由 _test.go 导入")
		}
		if name == "." {
			report(s, "受管项目不接受点导入")
		}
		if name == "_" && imp == manifest.Framework+"/bootstrap/entry" {
			report(s, "禁止手写启动入口")
		}
		if (strings.HasPrefix(rel, "sdk/") || strings.HasPrefix(rel, "docs/")) &&
			(manifest.Under(imp, p.Module) || p.Managed(imp)) {
			report(s, "独立交付物不能导入框架或域实现")
		}
		aliases[name] = imp
		switch {
		case imp == manifest.Framework+"/localstore" || imp == "modernc.org/sqlite" || imp == "github.com/duckdb/duckdb-go/v2":
			if !storage || dir != "internal/localstore" {
				report(s, "嵌入存储只能由声明的 internal/localstore 绑定")
			}
		case imp == "github.com/jackc/pgx/v5/stdlib", manifest.Under(imp, "database/sql"):
			if !storage || !(dir == "internal/migrate" || dir == "internal/localstore" && imp == "database/sql") {
				report(s, "database/sql 仅限声明的迁移器或离线 SQLite 存储")
			}
		case manifest.Under(imp, "github.com/jackc/pgx") && !storage && !compose:
			report(s, "数据库驱动只能出现在声明的存储或装配包")
		case manifest.Under(imp, manifest.Framework+"/bootstrap") && !compose && imp != manifest.Framework+"/bootstrap/entry":
			report(s, "禁止装配包以外的启动依赖")
		}
	}
	nonSQL := nonDatabaseCalls(f)
	// A Query(ctx, req) whose second argument is constructed as a
	// declared contract DTO is an RPC, not pgx.Query(ctx, sql, ...).
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Query" {
			return true
		}
		id, ok := call.Args[1].(*ast.Ident)
		if !ok || id.Obj == nil {
			return true
		}
		assignment, ok := id.Obj.Decl.(*ast.AssignStmt)
		if !ok || len(assignment.Rhs) != 1 {
			return true
		}
		literal, ok := assignment.Rhs[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		pkg, _ := importedType(literal.Type, aliases)
		if pkg != "" && p.ContractModule(pkg) != "" {
			nonSQL[selector] = true
		}
		return true
	})
	forwards := forwardedMounts(f)
	var firstSQL, firstHTTP ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		x, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		imp := ""
		if id, ok := x.X.(*ast.Ident); ok && id.Obj == nil {
			imp = aliases[id.Name]
		}
		sel := x.Sel.Name
		switch {
		case imp == "database/sql" && dir == "internal/localstore" && (sel == "OpenDB" || sel == "Open"):
			report(x.Sel, "本地存储只能通过 localstore.Open 或 localstore.OpenSQLiteReadOnly 装配")
		case (target.RequestGuard || len(target.Handlers) > 0 || p.IsHTTPAssembly(dir)) && imp == manifest.Framework && sel == "New":
			report(x.Sel, "声明 requestGuard 或 handlers 的目标必须使用生成的 newHTTPApp")
		case strings.HasPrefix(imp, p.Module+"/") && protocolOption(strings.TrimPrefix(imp, p.Module+"/"), sel):
			report(x.Sel, moveOption)
		case sel == "AppKitRegisterHTTP" && !transport:
			report(x.Sel, "HTTP 注册只能由生成的目标入口调用，请在 targets[].handlers 中声明")
		case imp == manifest.Framework+"/httpserver" && (sel == "Admit" || sel == "ActionMiddleware" || sel == "ObserveResponse"):
			report(x.Sel, "请求准入和响应观测只能由受管入口绑定")
		case imp == manifest.Framework+"/httpserver" && sel == "Guarded":
			report(x.Sel, "请求守卫只能由生成的嵌入入口绑定")
		case mountArity(sel) != 0:
			firstHTTP = x.Sel
			if !transport || !forwards[x] {
				report(x.Sel, "禁止手写 "+sel+"。"+systemMountFix)
			}
		case sel == "MountInternalService" || p.ContractModule(imp) != "" && (sel == "NewHTTPHandler" || sel == "NewHTTPHandlerV2"):
			report(x.Sel, "单次调用契约的服务端只能由 internalRPC 生成")
		case imp == manifest.Framework && sel == "NewEmbeddedRPC" && !compose:
			report(x.Sel, "嵌入 RPC 目标只能在装配包创建")
		case sel == "MountHandshake" || sel == "MountContractOperation" || sel == "MountOperation" || sel == "MountUserProtocol" || imp == manifest.Framework && (sel == "BindModuleHTTP" || sel == "ExposeProtocols" || sel == "ProtocolRoute" || sel == "ExposeContractRoutes" || sel == "ContractRoute" || sel == "ExposeOperations" || sel == "OperationBinding" || sel == "Middleware"):
			report(x.Sel, "HTTP 暴露与中间件只能由受管入口声明，请核对 .appkit.yml 和 http/*.appkit 后运行 appkit gen app")
		case imp == manifest.Framework+"/bootstrap/entry" && sel != "Flags":
			report(x.Sel, "entry 入口由生成器独占")
		case imp == manifest.Framework+"/bootstrap" && (sel == "Postgres" || strings.HasPrefix(sel, "Run") || strings.HasPrefix(sel, "Main")):
			report(x.Sel, "禁止手写启动，使用生成的 postgres 目标")
		case imp == "flag" && sel == "Parse" && target.Mode == "postgres":
			report(x.Sel, "服务参数由 entry.Main 统一解析")
		case imp == manifest.Framework && sel == "New" || imp == manifest.Framework+"/bootstrap" && (sel == "NewCore" || sel == "NewRunner") || sel == "BuildHandlers":
			if !compose || command && target.Mode != "embedded" || !slices.ContainsFunc(p.Targets, func(t manifest.Target) bool { return t.Mode == "embedded" }) {
				report(x.Sel, "嵌入式装配仅允许在声明的宿主中使用")
			}
		case imp == manifest.Framework && (sel == "Remote" || sel == "RemoteNamed" || sel == "Provide" || sel == "ProvideNamed" || sel == "ProvideContract" || sel == "ProvideContractNamed" || sel == "ModuleFunc" || sel == "NewRegistry"):
			if !compose {
				report(x.Sel, "服务注册只允许在系统装配包")
			}
		case imp == manifest.Framework+"/tx" && (sel == "Value" || sel == "With" || sel == "WithValue" || sel == "Strip") || imp == manifest.Framework+"/pgtx" && sel == "From":
			report(x.Sel, "禁止绕过受管事务")
		case imp == manifest.Framework+"/contract" && strings.HasPrefix(sel, "New") || p.ContractModule(imp) != "" && (strings.HasPrefix(sel, "NewClient") || strings.HasPrefix(sel, "NewSecureClient") || strings.HasPrefix(sel, "WrapService")):
			if !compose || strings.HasPrefix(sel, "NewClient") {
				report(x.Sel, "远程调用须在装配层绑定安全客户端")
			}
		case imp == "net/http" && (sel == "Server" || sel == "ResponseWriter" || sel == "Serve") || imp == "net" && strings.HasPrefix(sel, "Listen") || routeSelector(sel) || unsafeSelector(sel):
			firstHTTP = x.Sel
			if !transport {
				report(x.Sel, "HTTP 和协议入口只允许在声明的 transport 包")
			}
		case imp == manifest.Framework+"/pgtx" && sel != "DB" && sel != "Writer" && !(sel == "NewPool" && compose) && !storage:
			report(x.Sel, "事务操作只能在声明的 storage 包")
		case manifest.Under(imp, "github.com/jackc/pgx") && (strings.HasPrefix(sel, "Connect") || strings.HasPrefix(sel, "New") || strings.HasPrefix(sel, "ParseConfig")) && !storage:
			report(x.Sel, "连接只能由声明的存储包创建")
		case imp == "github.com/jackc/pgx/v5/pgxpool" && sel != "Pool" && !storage:
			report(x.Sel, "禁止旁路创建连接池")
		case !nonSQL[x] && systemSQL(sel) && imp != "syscall":
			firstSQL = x.Sel
			if !storage {
				report(x.Sel, "系统 SQL 只能出现在声明的 storage 包")
			}
		}
		return true
	})
	if firstSQL != nil && firstHTTP != nil {
		report(firstSQL, "HTTP 适配器不能直接执行 SQL，请通过服务调用存储包")
	}
}

// A pass-through method may decorate the generated handler. It cannot
// choose a new pattern, permission, scheme or policy. Check the parameter
// objects, not their spelling. Keep the call in the static review inventory.
func forwardedMounts(f *ast.File) map[*ast.SelectorExpr]bool {
	result := map[*ast.SelectorExpr]bool{}
declaration:
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Body == nil || len(fn.Body.List) != 1 {
			continue
		}
		arity := mountArity(fn.Name.Name)
		stmt, ok := fn.Body.List[0].(*ast.ExprStmt)
		if !ok || arity == 0 || fn.Type.Params.NumFields() != arity {
			continue
		}
		call, ok := stmt.X.(*ast.CallExpr)
		if !ok || len(call.Args) != arity {
			continue
		}
		sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != fn.Name.Name {
			continue
		}
		var params []*ast.Ident
		for _, field := range fn.Type.Params.List {
			params = append(params, field.Names...)
		}
		if len(params) != arity {
			continue
		}
		for i, expr := range call.Args[:arity-1] {
			arg, ok := ast.Unparen(expr).(*ast.Ident)
			if !ok || arg.Obj == nil || arg.Obj != params[i].Obj {
				continue declaration
			}
		}
		// The last argument may wrap the given handler, but a standalone
		// replacement that ignores it is an independent registration.
		ast.Inspect(call.Args[arity-1], func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Obj != nil && id.Obj == params[arity-1].Obj {
				result[sel] = true
			}
			return !result[sel]
		})
	}
	return result
}

func systemSQL(name string) bool {
	switch name {
	case "Exec", "Query", "QueryRow", "Begin", "BeginTx", "Acquire", "AcquireFunc", "AcquireAllIdle", "SendBatch", "CopyFrom", "Returning", "WithTx", "QueryExecModeSimpleProtocol":
		return true
	}
	return false
}

func checkPrograms(dir string, p *manifest.Project) ([]Problem, error) {
	var issues []Problem
	for _, v := range p.Targets {
		rel := "cmd/" + v.Name + "/program.go"
		_, f, err := workspace.ReadFile(dir, rel, maxFile)
		if err != nil {
			return nil, err
		}
		if !f.Exists {
			issues = append(issues, Problem{rel, 1, fmt.Sprintf("缺少 %s 目标的装配代码", v.Mode)})
		}
	}
	return issues, nil
}
