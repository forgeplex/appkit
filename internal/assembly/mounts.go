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

// MountCandidate is a call site, not a route. Do not copy argument expressions,
// handler bodies or path values into the report.
type MountCandidate struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Call   string `json:"call"`
	Method string `json:"method,omitempty"`
}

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
			return nil
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, rel, src, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("%s: 无法解析 HTTP 注册候选", rel)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			c, ok := node.(*ast.CallExpr)
			if !ok || len(c.Args) < 2 {
				return true
			}
			id, call, method := mountCall(c)
			if id == nil {
				return true
			}
			pos := set.PositionFor(id.Pos(), false)
			site := MountCandidate{File: rel, Line: pos.Line, Column: pos.Column, Call: call, Method: method}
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
func mountCall(c *ast.CallExpr) (*ast.Ident, string, string) {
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
			if id.Name == "MountOperation" {
				index = 1
			}
			return id, id.Name, patternMethod(literalPrefix(c.Args[index]))
		}
	default:
		return nil, "", ""
	}
	first := literalPrefix(c.Args[0])
	if method := patternMethod(first); method != "" {
		return id, "wrapper", method
	}
	// Split verb/path arguments can also be outbound calls. Limit this
	// heuristic to conventional registration names.
	name := strings.ToLower(id.Name)
	if strings.HasPrefix(name, "mount") || strings.HasPrefix(name, "register") {
		if strings.HasPrefix(first, "/") {
			return id, "wrapper", ""
		}
		// A path and a handler must follow a separate method.
		for i := 0; i < 2 && i+2 < len(c.Args); i++ {
			if method := httpVerb(literalString(c.Args[i])); method != "" {
				return id, "wrapper", method
			}
		}
	}
	return nil, "", ""
}

func literalPrefix(expr ast.Expr) string {
	for {
		b, ok := ast.Unparen(expr).(*ast.BinaryExpr)
		if !ok || b.Op != token.ADD {
			return literalString(expr)
		}
		expr = b.X
	}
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

func patternMethod(value string) string {
	method, _, found := strings.Cut(value, " /")
	if !found {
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
