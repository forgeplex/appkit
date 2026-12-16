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
		if !bytes.Contains(src, []byte("Mount")) && !bytes.Contains(src, []byte("Handle")) {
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
			sel, ok := ast.Unparen(c.Fun).(*ast.SelectorExpr)
			if !ok {
				return true
			}
			index := 0
			switch sel.Sel.Name {
			case "MountOperation":
				index = 1
			case "MountPublic", "MountAuthenticated", "MountPermission", "MountAuthScheme", "MountInternalService", "Mount", "Handle", "HandleFunc":
			default:
				return true
			}
			pos := set.PositionFor(sel.Sel.Pos(), false)
			site := MountCandidate{File: rel, Line: pos.Line, Column: pos.Column, Call: sel.Sel.Name}
			site.Method = literalHTTPMethod(c.Args[index])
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

func literalHTTPMethod(expr ast.Expr) string {
	lit, ok := ast.Unparen(expr).(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	value, err := strconv.Unquote(lit.Value)
	method, _, found := strings.Cut(value, " /")
	if err != nil || !found {
		return ""
	}
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD", "CONNECT", "TRACE":
		return method
	}
	return ""
}
