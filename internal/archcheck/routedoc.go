package archcheck

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/assembly"
)

var (
	routeDocDirectiveRe = regexp.MustCompile(`^@route(?:\s+(.*))?$`)
	routeDocKeyValRe    = regexp.MustCompile(`^([a-zA-Z0-9_-]+)\s*:\s*(.*)$`)
)

var allowedRouteDocDirectives = map[string]bool{
	"summary":     true,
	"desc":        true,
	"description": true,
	"tag":         true,
	"group":       true,
	"req":         true,
	"request":     true,
	"res":         true,
	"response":    true,
	"query":       true,
	"enum":        true,
	"deprecated":  true,
}

// checkRouteDocs checks leading // @route annotations on HTTP route registrations.
// Syntax errors (unknown @route directives, empty summary) are blocking violations;
// missing @route annotations on non-exempt routes are reported as non-blocking advice
// so existing repositories can adopt @route annotations incrementally.
func checkRouteDocs(dir string, advice *[]Violation, bindings ...assembly.AdapterBinding) ([]Violation, error) {
	var violations []Violation
	fset := token.NewFileSet()

	type parsedFile struct {
		abs  string
		rel  string
		dir  string
		file *ast.File
	}
	var files []parsedFile
	funcDocsByDir := map[string]map[string][]string{}

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" || name == "testdata" || name == "sqlc" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		relDir := filepath.ToSlash(filepath.Dir(rel))
		files = append(files, parsedFile{abs: path, rel: rel, dir: relDir, file: f})

		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || fn.Doc == nil {
				continue
			}
			if funcDocsByDir[relDir] == nil {
				funcDocsByDir[relDir] = map[string][]string{}
			}
			var lines []string
			for _, c := range fn.Doc.List {
				lines = append(lines, c.Text)
			}
			funcDocsByDir[relDir][fn.Name.Name] = lines
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	check := func(file string, line int, folder, routeLabel, handlerName string, comments []string) {
		if hName := extractSimpleHandlerIdent(handlerName); hName != "" {
			if dirDocs := funcDocsByDir[folder]; dirDocs != nil {
				comments = append(comments, dirDocs[hName]...)
			}
		}

		hasTag, summary, badKeys := parseRouteDocComments(comments)
		for _, bad := range badKeys {
			violations = append(violations, Violation{
				File: file,
				Line: line,
				Msg:  fmt.Sprintf("路由 %s 的 @route 指令 %q 非法（允许: summary, desc, tag, req, res, query, enum, deprecated）", routeLabel, bad),
			})
		}
		if !hasTag {
			if advice != nil {
				message := fmt.Sprintf("路由 %s 缺少 // @route <摘要> 注释（可用 `appkit viz -lint -changed` 生成模板）", routeLabel)
				if strings.HasSuffix(file, ".appkit") {
					message = fmt.Sprintf("路由 %s 缺少 @doc 摘要", routeLabel)
				}
				*advice = append(*advice, Violation{
					File: file,
					Line: line,
					Msg:  message,
				})
			}
		} else if strings.TrimSpace(summary) == "" {
			violations = append(violations, Violation{
				File: file,
				Line: line,
				Msg:  fmt.Sprintf("路由 %s 写了 @route 注释但缺少摘要内容", routeLabel),
			})
		}

	}
	generated := map[string]bool{}
	for _, b := range bindings {
		generated[b.GeneratedFile()] = true
		// The imported protocol and its documentation remain domain-owned.
		if b.Expose != "" || isRouteDocExempt(b.Pattern, b.Handler) {
			continue
		}
		var comments []string
		if b.Doc != "" {
			for _, line := range strings.Split(b.Doc, "\n") {
				comments = append(comments, "// @route "+line)
			}
		}
		check(b.Source, b.Line, b.Adapter, b.Pattern, b.Handler, comments)
	}
	fileLineCache := map[string][]string{}
	for _, pf := range files {
		if generated[pf.rel] {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			routeLabel, handlerName, ok := matchRouteMountCall(fset, call)
			if !ok {
				return true
			}
			if isRouteDocExempt(routeLabel, handlerName) {
				return true
			}

			pos := fset.Position(call.Pos())
			var comments []string
			comments = append(comments, readLeadingCommentLines(pf.abs, pos.Line, fileLineCache)...)
			check(pf.rel, pos.Line, pf.dir, routeLabel, handlerName, comments)
			return true
		})
	}
	return violations, nil
}

func matchRouteMountCall(fset *token.FileSet, call *ast.CallExpr) (routeLabel, handlerExpr string, ok bool) {
	if id, isIdent := call.Fun.(*ast.Ident); isIdent {
		switch id.Name {
		case "mountAdmin", "mountAgent", "mountMerchant", "mountPerm", "mountRoute", "mount":
			if len(call.Args) >= 3 {
				if pat, isStr := unquoteStringLit(call.Args[0]); isStr && strings.Contains(pat, "/") {
					return pat, astExprString(fset, call.Args[2]), true
				}
				if m := parseHTTPMethodSel(call.Args[0]); m != "" {
					if pat, isStr := unquoteStringLit(call.Args[1]); isStr && strings.HasPrefix(pat, "/") {
						return m + " " + pat, astExprString(fset, call.Args[2]), true
					}
				}
			}
		}
		return "", "", false
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", "", false
	}
	switch sel.Sel.Name {
	case "MountUserProtocol", "MountHandshake", "MountOperation":
		if len(call.Args) != 4 {
			return "", "", false
		}
		pat, ok := unquoteStringLit(call.Args[1])
		return pat, astExprString(fset, call.Args[3]), ok
	case "MountPublic", "MountPermission", "MountAuth", "MountAuthenticated", "MountAuthScheme", "Mount":
		if len(call.Args) < 2 {
			return "", "", false
		}
		pat := astExprString(fset, call.Args[0])
		if unq, isStr := unquoteStringLit(call.Args[0]); isStr {
			pat = unq
		}
		handlerArgIdx := 1
		if sel.Sel.Name == "MountPermission" && len(call.Args) >= 3 {
			handlerArgIdx = 2
		} else if sel.Sel.Name == "MountAuthScheme" && len(call.Args) >= 4 {
			handlerArgIdx = 3
		}
		return pat, astExprString(fset, call.Args[handlerArgIdx]), true
	}
	return "", "", false
}

func isRouteDocExempt(routeLabel, handlerExpr string) bool {
	if strings.HasSuffix(routeLabel, "/ping") || strings.Contains(routeLabel, "PingPattern") {
		return true
	}
	if strings.Contains(handlerExpr, "ProbeHandler") || strings.Contains(handlerExpr, "NewPingHandler") {
		return true
	}
	return false
}

func parseRouteDocComments(lines []string) (hasTag bool, summary string, unknown []string) {
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "//"))
		m := routeDocDirectiveRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		hasTag = true
		rest := strings.TrimSpace(m[1])
		if rest == "" {
			continue
		}
		if kv := routeDocKeyValRe.FindStringSubmatch(rest); kv != nil {
			key := strings.ToLower(strings.TrimSpace(kv[1]))
			val := strings.TrimSpace(kv[2])
			if !allowedRouteDocDirectives[key] {
				unknown = append(unknown, key)
			} else if key == "summary" && summary == "" {
				summary = val
			}
		} else if summary == "" {
			summary = rest
		}
	}
	return hasTag, summary, unknown
}

func readLeadingCommentLines(absFile string, lineNum int, cache map[string][]string) []string {
	lines, ok := cache[absFile]
	if !ok {
		b, err := os.ReadFile(absFile)
		if err != nil {
			cache[absFile] = nil
			return nil
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			lines = append(lines, sc.Text())
		}
		cache[absFile] = lines
	}
	if lineNum <= 1 || lineNum > len(lines) {
		return nil
	}
	var out []string
	for i := lineNum - 2; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "//") {
			out = append(out, t)
		} else {
			break
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func unquoteStringLit(expr ast.Expr) (string, bool) {
	bl, ok := expr.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(bl.Value)
	return s, err == nil
}

func parseHTTPMethodSel(expr ast.Expr) string {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	switch sel.Sel.Name {
	case "MethodGet":
		return "GET"
	case "MethodPost":
		return "POST"
	case "MethodPut":
		return "PUT"
	case "MethodPatch":
		return "PATCH"
	case "MethodDelete":
		return "DELETE"
	default:
		return ""
	}
}

func astExprString(fset *token.FileSet, expr ast.Expr) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, fset, expr)
	return buf.String()
}

func extractSimpleHandlerIdent(handlerExpr string) string {
	s := strings.TrimSpace(handlerExpr)
	if idx := strings.LastIndex(s, ","); idx >= 0 {
		s = strings.TrimSpace(s[idx+1:])
	}
	s = strings.TrimRight(s, ")")
	if idx := strings.Index(s, "("); idx >= 0 {
		s = s[:idx]
	}
	if dot := strings.LastIndex(s, "."); dot >= 0 {
		s = s[dot+1:]
	}
	return strings.TrimSpace(s)
}
