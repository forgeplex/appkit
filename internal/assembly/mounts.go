package assembly

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/workspace"
)

// AdapterMount marks the four direct registration forms recognized by the
// source policy and route inventory. A dynamic site is still a candidate.
func (c MountCandidate) AdapterMount() bool { return adapterMount(c.Call) }

// MountCandidate is a call site, not a route. Do not copy argument expressions,
// handler bodies or path values into the report.
type MountCandidate struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Call   string `json:"call"`
	Method string `json:"method,omitempty"`
	Next   string `json:"next"`
}

const systemMountFix = "在 http/*.appkit 声明 @handler 或 @expose，按需配置 @middleware，移除手写注册并运行 appkit gen app"
const domainMountFix = "在 contract/*.appkit 声明域服务或协议，移除手写注册并运行 appkit gen app"

func (c MountCandidate) advice() string {
	switch {
	case c.AdapterMount():
		return "受管宿主请" + systemMountFix
	case c.Call == "Handle" || c.Call == "HandleFunc" || c.Call == "wrapper" || c.Call == "Mount":
		return "核对调用方和监听面。独立服务需单独验证，受管入口请在 DSL 声明"
	default:
		return "核对域契约及目标的显式暴露范围，使用生成的入口"
	}
}

// mountCandidates consumes matching entries in the fresh rendering. Missing
// or stale files remain in generated, even if they contain no mount call.
func mountCandidates(dir string, generated map[string][]byte) ([]MountCandidate, error) {
	var sites []MountCandidate
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "testdata" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		path, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(path)
		src, _, err := workspace.ReadFile(dir, rel, maxFile)
		if err != nil {
			return err
		}
		if body, ok := generated[rel]; ok && bytes.Equal(body, src) {
			delete(generated, rel)
			return nil
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, rel, src, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("%s: 无法解析 HTTP 注册候选", rel)
		}
		httpNames := make(map[string]string)
		for _, spec := range file.Imports {
			if path, _ := strconv.Unquote(spec.Path.Value); path == "net/http" {
				name := "http"
				if spec.Name != nil {
					name = spec.Name.Name
				}
				httpNames[name] = path
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			c, ok := node.(*ast.CallExpr)
			if !ok || len(c.Args) < 2 {
				return true
			}
			id, call, method := mountCall(c, httpNames)
			if id == nil {
				return true
			}
			pos := set.PositionFor(id.Pos(), false)
			site := MountCandidate{File: rel, Line: pos.Line, Column: pos.Column, Call: call, Method: method}
			site.Next = site.advice()
			sites = append(sites, site)
			return true
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sites, nil
}

// mountCall reports each syntactic site once. Only known framework and mux
// selectors may expose their name. Local registration functions are arbitrary.
func mountCall(c *ast.CallExpr, httpNames map[string]string) (*ast.Ident, string, string) {
	f := ast.Unparen(c.Fun)
	switch x := f.(type) {
	case *ast.IndexExpr:
		f = ast.Unparen(x.X)
	case *ast.IndexListExpr:
		f = ast.Unparen(x.X)
	}
	var id *ast.Ident
	switch x := f.(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
		if routeSelector(id.Name) {
			index := 0
			if id.Name == "MountHandshake" || id.Name == "MountContractOperation" || id.Name == "MountOperation" || id.Name == "MountUserProtocol" {
				index = 1
			}
			return id, id.Name, patternMethod(mountPrefix(c.Args[index], httpNames), true)
		}
	default:
		return nil, "", ""
	}
	first := mountPrefix(c.Args[0], httpNames)
	// Split verb/path arguments can also be outbound calls. Limit this
	// heuristic to conventional registration names.
	name := strings.ToLower(id.Name)
	registration := strings.HasPrefix(name, "mount") || strings.HasPrefix(name, "register")
	if method := patternMethod(first, registration); method != "" {
		return id, "wrapper", method
	}
	if registration {
		if strings.HasPrefix(first, "/") {
			return id, "wrapper", ""
		}
		// A path and a handler must follow a separate method.
		for i := 0; i < 2 && i+2 < len(c.Args); i++ {
			if method := httpVerb(mountAtom(c.Args[i], httpNames)); method != "" {
				return id, "wrapper", method
			}
		}
	}
	return nil, "", ""
}

// Inspect only the leading operands. A method selector needs the next
// literal to distinguish MethodGet+" /items" from MethodGet+suffix.
func mountPrefix(expr ast.Expr, httpNames map[string]string) string {
	var next ast.Expr
	for {
		b, ok := ast.Unparen(expr).(*ast.BinaryExpr)
		if !ok || b.Op != token.ADD {
			first := mountAtom(expr, httpNames)
			if next != nil && httpVerb(first) != "" {
				return first + literalString(next)
			}
			return first
		}
		expr, next = b.X, b.Y
	}
}

func mountAtom(expr ast.Expr, httpNames map[string]string) string {
	pkg, name := importedType(ast.Unparen(expr), httpNames)
	if pkg == "net/http" {
		switch name {
		case "MethodGet", "MethodPost", "MethodPut", "MethodPatch", "MethodDelete", "MethodOptions", "MethodHead", "MethodConnect", "MethodTrace":
			return strings.ToUpper(name[len("Method"):])
		}
	}
	return literalString(expr)
}

func literalString(expr ast.Expr) string {
	lit, ok := ast.Unparen(expr).(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return ""
	}
	return value
}

func patternMethod(value string, registration bool) string {
	method, rest, found := strings.Cut(value, " ")
	if !found || !(strings.HasPrefix(rest, "/") || registration && rest == "") {
		return ""
	}
	return httpVerb(method)
}

func httpVerb(method string) string {
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD", "CONNECT", "TRACE":
		return method
	}
	return ""
}

func adapterMount(name string) bool {
	switch name {
	case "MountPublic", "MountAuthenticated", "MountPermission", "MountAuthScheme":
		return true
	}
	return false
}
