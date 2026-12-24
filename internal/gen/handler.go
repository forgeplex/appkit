package gen

import (
	"fmt"
	"go/ast"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"golang.org/x/mod/module"
)

// HandlerConstructor comes from a package-level NewHandler declaration.
// Only type names and import paths enter generated code, never bodies or
// argument expressions. The compiler checks method sets and exact types.
type HandlerConstructor struct {
	Args         []handlerArg
	ReturnsError bool
}
type handlerArg struct {
	pkg, name string
	pointer   bool
}

func (s HTTPSet) LocalHandlers() bool {
	return slices.ContainsFunc(s.Routes, func(r HTTPRoute) bool { return r.Expose == "" })
}

func (s *HTTPSet) ReadConstructor(file *ast.File, set *token.FileSet) error {
	for _, decl := range file.Decls {
		if types, ok := decl.(*ast.GenDecl); ok && types.Tok == token.TYPE {
			s.readNativeFields(file, types)
		}
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "NewHandler" {
			continue
		}
		where := set.PositionFor(fn.Pos(), false)
		if s.Constructor != nil {
			return fmt.Errorf("%s: expected one NewHandler per adapter, independent of build tags", where)
		}
		sig := fn.Type
		bad := fmt.Errorf("%s: expected func NewHandler(deps...) *Handler or (*Handler, error)", where)
		if fn.Body == nil || sig.TypeParams != nil || sig.Results.NumFields() < 1 || sig.Results.NumFields() > 2 {
			return bad
		}
		results := sig.Results.List
		ptr, ok := ast.Unparen(results[0].Type).(*ast.StarExpr)
		if !ok || !handlerIdent(ptr.X, "Handler") || sig.Results.NumFields() != len(results) || len(results) == 2 && !handlerIdent(results[1].Type, "error") {
			return bad
		}
		ctor := &HandlerConstructor{ReturnsError: len(results) == 2}
		for _, f := range sig.Params.List {
			arg, err := handlerParameter(file, f.Type)
			if err != nil {
				return fmt.Errorf("%s: NewHandler: %w", set.PositionFor(f.Pos(), false), err)
			}
			if len(f.Names) > 1 || slices.Contains(ctor.Args, arg) {
				return fmt.Errorf("%s: repeated dependency %s, use a named dependency struct", where, arg.name)
			}
			ctor.Args = append(ctor.Args, arg)
		}
		s.Constructor = ctor
	}
	return nil
}

// Preserve the identity of an already configured handler. In particular an
// auth scheme may inspect additional interfaces of the original value. Fields
// use the same @handler selector as methods; the compiler verifies both.
func (s *HTTPSet) readNativeFields(f *ast.File, declaration *ast.GenDecl) {
	for _, spec := range declaration.Specs {
		t := spec.(*ast.TypeSpec)
		st, ok := ast.Unparen(t.Type).(*ast.StructType)
		if !ok || t.Name.Name != "Handler" {
			continue
		}
		for _, field := range st.Fields.List {
			arg, err := handlerParameter(f, field.Type)
			if err != nil || arg.pointer || arg.pkg != "net/http" || (arg.name != "Handler" && arg.name != "HandlerFunc") {
				continue
			}
			for _, name := range field.Names {
				if s.nativeFields == nil {
					s.nativeFields = map[string]string{}
				}
				s.nativeFields[name.Name] = arg.name
			}
		}
	}
}

// CheckNativeHandlers runs after all declarations have been read. An
// authentication wrapper may require the concrete native value. Decorating
// it first would silently discard its additional methods or marker type.
func (s HTTPSet) CheckNativeHandlers() error {
	for _, r := range s.Routes {
		if r.Expose != "" {
			continue
		}
		field := s.nativeFields[r.Handler]
		if field != "" && r.Typed() {
			return fmt.Errorf("%s: an http.Handler field requires a native route", r.Location)
		}
		if r.Access.Scheme != "" && len(r.Middleware) != 0 && (field == "Handler" || r.Handler == "ServeHTTP" && field == "" && !r.Typed()) {
			return fmt.Errorf("%s: @middleware would hide the concrete @handler %s from @scheme. Use a named method when the scheme only needs http.Handler, or keep the original handler without action middleware", r.Location, r.Handler)
		}
	}
	return nil
}

func handlerIdent(x ast.Expr, name string) bool {
	id, ok := ast.Unparen(x).(*ast.Ident)
	return ok && id.Name == name
}

func handlerParameter(f *ast.File, x ast.Expr) (a handlerArg, err error) {
	x = ast.Unparen(x)
	if ptr, ok := x.(*ast.StarExpr); ok {
		a.pointer = true
		x = ast.Unparen(ptr.X)
	}
	switch v := x.(type) {
	case *ast.Ident:
		if v.Name != "_" && v.Name != "Handler" {
			a.name = v.Name
			return a, nil
		}
	case *ast.SelectorExpr:
		for _, spec := range f.Imports {
			pkg, _ := strconv.Unquote(spec.Path.Value)
			name := path.Base(pkg)
			if spec.Name != nil {
				name = spec.Name.Name
			}
			if !handlerIdent(v.X, name) {
				continue
			}
			if a.pkg != "" || module.CheckImportPath(pkg) != nil || pkg == "C" || !v.Sel.IsExported() || pkg == manifest.Framework && v.Sel.Name == "Registry" {
				break
			}
			a.name, a.pkg = v.Sel.Name, pkg
			return a, nil
		}
		return a, fmt.Errorf("expected an imported dependency with an explicit package name")
	}
	return a, fmt.Errorf("use a named dependency type or a pointer to one")
}

func (c *HandlerConstructor) dependencies(imports map[string]bool) (map[string]string, []string) {
	aliases := map[string]string{}
	var args []string
	for _, arg := range c.Args {
		t := arg.name
		if arg.pkg != "" {
			name := aliases[arg.pkg]
			if name == "" {
				if imports[arg.pkg] {
					name = path.Base(arg.pkg)
				} else {
					name = "appkitDep" + strconv.Itoa(len(aliases))
					aliases[arg.pkg] = name
					imports[arg.pkg] = true
				}
			}
			t = name + "." + t
		}
		if arg.pointer {
			t = "*" + t
		}
		args = append(args, t)
	}
	return aliases, args
}

func (c *HandlerConstructor) writeProvider(b *strings.Builder, args []string, service string) {
	// The first selected binding initializes the shared handler. Register
	// each entry in its own declared order, including reversed service lists.
	fmt.Fprintf(b, `func AppKitRegisterHTTP(reg *appkit.Registry) func(string) {
    entries:=reg.HTTPEntries(%q)
    var attach func(string)error
    return func(entry string){
        if !slices.Contains(entries,entry){return}
        reg.Setup(func(context.Context)error{
            if attach==nil{
`, service)
	// The owner may publish handles in its own Setup, after migrations.
	// Install and resolve in our immediately following Setup so migration-only
	// runs never build an HTTP handler and registration order stays stable.
	b.WriteString("appkit.Provide(reg,func(reg *appkit.Registry)(*Handler,error){\n")
	var names []string
	for i, typ := range args {
		name := "dep" + strconv.Itoa(i)
		fmt.Fprintf(b, "%s,err:=appkit.Resolve[%s](reg);if err!=nil{return nil,err}\n", name, typ)
		names = append(names, name)
	}
	fmt.Fprintf(b, "return NewHandler(%s)", strings.Join(names, ","))
	if !c.ReturnsError {
		b.WriteString(",nil")
	}
	b.WriteString("\n})\n")
	b.WriteString("h,err:=appkit.Resolve[*Handler](reg);if err!=nil{return err}\n")
}
