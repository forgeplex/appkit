package gen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// ConsumerMethod is one unary method from a pinned service interface.
// Request and Response are exported DTO names in the same package, or empty.
type ConsumerMethod struct {
	Name, Request, Response string
}

// SelectConsumerMethods reads one static package from the pinned module archive.
// Do not first build the entire client, find the first matching declaration,
// or make platform-specific choices on behalf of the approval job.
func SelectConsumerMethods(files map[string][]byte, service string, names []string) ([]ConsumerMethod, error) {
	if (service != "Service" && service != "ServiceV2") || len(names) == 0 {
		return nil, fmt.Errorf("需要 Service 或 ServiceV2 的非空一元方法集合")
	}
	fset := token.NewFileSet()
	var src *ast.File
	var iface *ast.InterfaceType
	var pkg string
	types := map[string]int{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !eligibleWrapSource(name) || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		f, err := parser.ParseFile(fset, name, bytes.NewReader(files[name]), parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("未核验：无法解析契约文件 %s", name)
		}
		if pkg != "" && pkg != f.Name.Name {
			return nil, fmt.Errorf("未核验：契约包名有歧义")
		}
		pkg = f.Name.Name
		for _, decl := range f.Decls {
			group, ok := decl.(*ast.GenDecl)
			if !ok || group.Tok != token.TYPE {
				continue
			}
			for _, spec := range group.Specs {
				typ := spec.(*ast.TypeSpec)
				types[typ.Name.Name]++
				if typ.Name.Name != service {
					continue
				}
				if src != nil {
					return nil, fmt.Errorf("%s 声明存在歧义", service)
				}
				src = f
				iface, ok = typ.Type.(*ast.InterfaceType)
				if !ok || typ.TypeParams != nil || typ.Assign.IsValid() {
					return nil, fmt.Errorf("%s 必须为具名的非泛型接口", service)
				}
			}
		}
	}
	if iface == nil {
		return nil, fmt.Errorf("固定契约包未声明 %s", service)
	}
	imp := findImport(src, "context")
	if imp == nil {
		return nil, fmt.Errorf("%s 未引入 context", service)
	}
	if path, _ := strconv.Unquote(imp.Path.Value); path != "context" {
		return nil, fmt.Errorf("%s 的 context 并非标准库", service)
	}
	byName := map[string]*ast.FuncType{}
	for _, field := range iface.Methods.List {
		fn, ok := field.Type.(*ast.FuncType)
		if !ok || len(field.Names) != 1 {
			return nil, fmt.Errorf("%s 不支持嵌入接口", service)
		}
		name := field.Names[0].Name
		if byName[name] != nil {
			return nil, fmt.Errorf("%s.%s 存在歧义", service, name)
		}
		byName[name] = fn
	}
	dto := func(expr ast.Expr) (string, bool) {
		if expr == nil {
			return "", true
		}
		id, ok := expr.(*ast.Ident)
		if !ok || !id.IsExported() || types[id.Name] != 1 {
			return "", false
		}
		return id.Name, true
	}
	var out []ConsumerMethod
	for _, name := range names {
		fn := byName[name]
		if fn == nil {
			return nil, fmt.Errorf("%s 不含方法 %s，请核对服务、方法名和契约版本", service, name)
		}
		m, reason := checkSignature(name, fn)
		if reason != "" {
			return nil, fmt.Errorf("%s.%s 的一元签名不支持：%s", service, name, reason)
		}
		req, reqOK := dto(m.req)
		resp, respOK := dto(m.resp)
		if !reqOK || !respOK {
			return nil, fmt.Errorf("%s.%s 要求同一契约包中无歧义的导出 DTO", service, name)
		}
		out = append(out, ConsumerMethod{Name: name, Request: req, Response: resp})
	}
	return out, nil
}
