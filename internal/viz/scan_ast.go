package viz

import (
	"bytes"
	"github.com/forgeplex/appkit/internal/manifest"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

func scanRepoGoAST(repoDir string, repo *RepoInfo, cfg *manifest.Project, constMap map[string]string) {
	fset := token.NewFileSet()
	var parsedFiles []*parsedGoFile

	sites, generated := adapterRoutes(repo, cfg)
	seen := map[string]bool{}
	readFile := func(path string) {
		rel, _ := filepath.Rel(repoDir, path)
		rel = filepath.ToSlash(rel)
		if seen[rel] {
			return
		}
		seen[rel] = true
		data, err := os.ReadFile(path)
		if err != nil {
			return
		}
		repo.TotalGoFiles++
		repo.TotalGoLines += bytes.Count(data, []byte("\n")) + 1
		if generated[rel] {
			return
		}
		f, err := parser.ParseFile(fset, path, data, 0)
		if err != nil {
			return
		}
		parsedFiles = append(parsedFiles, &parsedGoFile{rel: rel, pkg: f.Name.Name, file: f, sites: sites[rel]})
		collectStringConsts(f, f.Name.Name, constMap)
	}
	internalDir := filepath.Join(repoDir, "internal")
	_ = filepath.WalkDir(internalDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "sqlc" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".go") && !strings.HasSuffix(d.Name(), "_test.go") {
			readFile(path)
		}
		return nil
	})
	// Use the existing declaration inventory for adapters outside internal/.
	for _, rel := range slices.Sorted(maps.Keys(sites)) {
		readFile(filepath.Join(repoDir, rel))
	}
	// The same package still owns its scheme and permission declarations
	// after the last manual registration moves to DSL.
	for _, file := range slices.Sorted(maps.Keys(generated)) {
		dir := filepath.Join(repoDir, filepath.Dir(file))
		files, _ := os.ReadDir(dir)
		for _, entry := range files {
			name := entry.Name()
			if entry.Type().IsRegular() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
				readFile(filepath.Join(dir, name))
			}
		}
	}

	for _, pf := range parsedFiles {
		resolveConstAliases(pf.file, pf.pkg, constMap)
	}

	subTopicSet := map[string]bool{}
	pubTopicSet := map[string]bool{}
	permSeen := map[string]bool{}
	authSchemeSeen := map[string]bool{}
	authPolicySeen := map[string]bool{}
	routeSeen := map[string]bool{}
	surfaceMap := map[string]*SurfaceInfo{}
	healthSeen := map[string]bool{}
	provideSeen := map[string]bool{}
	consumeSeen := map[string]bool{}
	errSeen := map[string]bool{}
	workerSeen := map[string]bool{}

	for _, pf := range parsedFiles {
		extractPermissions(pf, repo, constMap, permSeen)
		extractAuthSchemesAndPolicies(pf, repo, constMap, authSchemeSeen, authPolicySeen)

		if strings.Contains(pf.rel, "gen/inbox/") || pf.pkg == "inbox" {
			extractInboxTopics(pf.file, pf.pkg, constMap, subTopicSet)
		}
		if strings.Contains(strings.ToLower(filepath.Base(pf.rel)), "event") {
			extractEventConsts(pf.file, pf.pkg, constMap, pubTopicSet)
		}
		if strings.Contains(strings.ToLower(filepath.Base(pf.rel)), "error") {
			extractErrorCodes(pf.file, errSeen, &repo.ErrorCodes)
		}

		isModuleFile := strings.Contains(pf.rel, "internal/module/") || pf.pkg == "module"
		extractModuleWiring(fset, pf, repo, constMap, isModuleFile, provideSeen, consumeSeen, routeSeen, surfaceMap, healthSeen, workerSeen, subTopicSet, pubTopicSet)
	}
	if repo.Declarations != nil {
		repo.Declarations.UnresolvedSites = 0
		for _, pending := range sites {
			repo.Declarations.UnresolvedSites += len(pending)
		}
	}
	scanCmdSurfaces(repoDir, constMap, surfaceMap)

	for _, rt := range repo.Routes {
		if rt.Surface == "" {
			continue
		}
		si, ok := surfaceMap[rt.Surface]
		if !ok {
			si = &SurfaceInfo{Name: rt.Surface, File: rt.File, Line: rt.Line}
			surfaceMap[rt.Surface] = si
		}
		si.RouteCount++
	}
	if len(surfaceMap) > 0 {
		names := make([]string, 0, len(surfaceMap))
		for name := range surfaceMap {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			repo.Surfaces = append(repo.Surfaces, *surfaceMap[name])
		}
	}

	sort.Strings(repo.ErrorCodes)
	sort.Strings(repo.Workers)
	for t := range subTopicSet {
		repo.SubscribedTopics = append(repo.SubscribedTopics, t)
	}
	sort.Strings(repo.SubscribedTopics)
	for t := range pubTopicSet {
		if !subTopicSet[t] {
			repo.PublishedTopics = append(repo.PublishedTopics, t)
		}
	}
	sort.Strings(repo.PublishedTopics)
}

type parsedGoFile struct {
	sites adapterSites
	rel   string
	pkg   string
	file  *ast.File
}

// scanCmdSurfaces scans cmd/**/*.go for appkit.Surface(name, addr, ...) declarations
// so composition roots that declare named HTTP surfaces in cmd/main.go populate repo.Surfaces.
func scanCmdSurfaces(repoDir string, constMap map[string]string, surfaceMap map[string]*SurfaceInfo) {
	cmdDir := filepath.Join(repoDir, "cmd")
	fset := token.NewFileSet()
	_ = filepath.WalkDir(cmdDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(repoDir, path)
		pkg := f.Name.Name
		collectStringConsts(f, pkg, constMap)
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 1 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Surface" {
				return true
			}
			xid, ok := sel.X.(*ast.Ident)
			if !ok || xid.Name != "appkit" {
				return true
			}
			sname, ok := resolveStringExpr(call.Args[0], pkg, constMap)
			if !ok || sname == "" {
				return true
			}
			addr := ""
			if len(call.Args) >= 2 {
				if v, ok := resolveStringExpr(call.Args[1], pkg, constMap); ok {
					addr = v
				} else {
					rawAddr := strings.TrimSpace(exprString(fset, call.Args[1]))
					if len(rawAddr) <= 48 && !strings.Contains(rawAddr, "\n") {
						addr = rawAddr
					}
				}
			}
			pos := fset.Position(call.Pos())
			if si, exists := surfaceMap[sname]; !exists {
				surfaceMap[sname] = &SurfaceInfo{
					Name: sname,
					Addr: addr,
					File: filepath.ToSlash(rel),
					Line: pos.Line,
				}
			} else if si.Addr == "" && addr != "" {
				si.Addr = addr
			}
			return true
		})
		return nil
	})
}

func collectStringConsts(f *ast.File, pkg string, constMap map[string]string) {
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				if bl, ok := vs.Values[i].(*ast.BasicLit); ok && bl.Kind == token.STRING {
					if unq, err := strconv.Unquote(bl.Value); err == nil {
						constMap[pkg+"."+name.Name] = unq
						constMap[name.Name] = unq
					}
				}
			}
		}
	}
}

func resolveConstAliases(f *ast.File, pkg string, constMap map[string]string) {
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				if val, ok := resolveStringExpr(vs.Values[i], pkg, constMap); ok {
					constMap[pkg+"."+name.Name] = val
					constMap[name.Name] = val
				}
			}
		}
	}
}

func resolveStringExpr(expr ast.Expr, pkg string, constMap map[string]string) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			if unq, err := strconv.Unquote(e.Value); err == nil {
				return unq, true
			}
		}
	case *ast.Ident:
		// Prefer a lexical constant (including function-local constants)
		// over an unrelated package-level declaration with the same name.
		if e.Obj != nil && e.Obj.Kind == ast.Con {
			if decl, ok := e.Obj.Decl.(*ast.ValueSpec); ok {
				for i, name := range decl.Names {
					if name.Name == e.Name && i < len(decl.Values) {
						if lit, ok := decl.Values[i].(*ast.BasicLit); ok {
							return resolveStringExpr(lit, pkg, constMap)
						}
					}
				}
			}
		}
		if v, ok := constMap[pkg+"."+e.Name]; ok {
			return v, true
		}
		if v, ok := constMap[e.Name]; ok {
			return v, true
		}
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok {
			key := x.Name + "." + e.Sel.Name
			if v, ok := constMap[key]; ok {
				return v, true
			}
			if v, ok := constMap[e.Sel.Name]; ok {
				return v, true
			}
		}
	}
	return "", false
}

func exprString(fset *token.FileSet, expr ast.Expr) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, fset, expr)
	return buf.String()
}

func extractErrorCodes(f *ast.File, seen map[string]bool, out *[]string) {
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || (gd.Tok != token.VAR && gd.Tok != token.CONST) {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, name := range vs.Names {
				if strings.HasPrefix(name.Name, "Err") && !seen[name.Name] {
					seen[name.Name] = true
					*out = append(*out, name.Name)
				}
			}
		}
	}
}

func extractPermissions(pf *parsedGoFile, repo *RepoInfo, constMap map[string]string, seen map[string]bool) {
	alias := ""
	for _, spec := range pf.file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err == nil && path == "github.com/forgeplex/appkit" {
			alias = "appkit"
			if spec.Name != nil {
				alias = spec.Name.Name
			}
			break
		}
	}
	if alias == "" || alias == "_" {
		return
	}
	permissionType := func(expr ast.Expr) bool {
		if id, ok := expr.(*ast.Ident); ok {
			return alias == "." && id.Name == "PermissionDecl"
		}
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "PermissionDecl" {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && id.Name == alias
	}
	extractDeclLit := func(cl *ast.CompositeLit) {
		p := PermissionInfo{Repo: repo.Name, Domain: repo.Domain}
		for _, elt := range cl.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			id, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			val, ok := resolveStringExpr(kv.Value, pf.pkg, constMap)
			switch id.Name {
			case "Code":
				if ok {
					p.Code = val
				}
				if ident, isId := kv.Value.(*ast.Ident); isId {
					p.ConstName = ident.Name
				}
			case "Name":
				if ok {
					p.Name = val
				}
			case "Category":
				if ok {
					p.Category = val
				}
			case "Description":
				if ok {
					p.Description = val
				}
			}
		}
		// Registry.Permissions accepts non-empty codes, including protocol permissions.
		if p.Code != "" && !seen[p.Code] {
			seen[p.Code] = true
			repo.Permissions = append(repo.Permissions, p)
		}
	}

	ast.Inspect(pf.file, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		// Case 1: explicit appkit.PermissionDecl{...}
		if permissionType(cl.Type) {
			extractDeclLit(cl)
			return false
		}
		// Case 2: slice []appkit.PermissionDecl{ {Code: ...}, ... }
		if at, ok := cl.Type.(*ast.ArrayType); ok {
			if permissionType(at.Elt) {
				for _, elt := range cl.Elts {
					if elemLit, ok := elt.(*ast.CompositeLit); ok {
						extractDeclLit(elemLit)
					}
				}
				return false
			}
		}
		return true
	})
}

func resolveStringSliceExpr(expr ast.Expr, pkg string, constMap map[string]string) []string {
	cl, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	var out []string
	for _, elt := range cl.Elts {
		if v, ok := resolveStringExpr(elt, pkg, constMap); ok && v != "" {
			out = append(out, v)
		}
	}
	return out
}

func extractAuthSchemesAndPolicies(pf *parsedGoFile, repo *RepoInfo, constMap map[string]string, schemeSeen, policySeen map[string]bool) {
	extractSchemeLit := func(cl *ast.CompositeLit) {
		sc := AuthSchemeInfo{Repo: repo.Name, Domain: repo.Domain}
		for _, elt := range cl.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			id, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			val, ok := resolveStringExpr(kv.Value, pf.pkg, constMap)
			if !ok {
				continue
			}
			switch id.Name {
			case "Name":
				sc.Name = val
			case "DisplayName":
				sc.DisplayName = val
			case "Mechanism":
				sc.Mechanism = val
			case "Description":
				sc.Description = val
			}
		}
		if sc.Name != "" && !schemeSeen[sc.Name] {
			schemeSeen[sc.Name] = true
			repo.AuthSchemes = append(repo.AuthSchemes, sc)
		}
	}

	extractPolicyLit := func(cl *ast.CompositeLit) {
		pol := AuthPolicyInfo{Repo: repo.Name, Domain: repo.Domain}
		for _, elt := range cl.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			id, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			switch id.Name {
			case "Scheme":
				if val, ok := resolveStringExpr(kv.Value, pf.pkg, constMap); ok {
					pol.Scheme = val
				}
			case "Code":
				if val, ok := resolveStringExpr(kv.Value, pf.pkg, constMap); ok {
					pol.Code = val
				}
			case "Name":
				if val, ok := resolveStringExpr(kv.Value, pf.pkg, constMap); ok {
					pol.Name = val
				}
			case "Category":
				if val, ok := resolveStringExpr(kv.Value, pf.pkg, constMap); ok {
					pol.Category = val
				}
			case "Description":
				if val, ok := resolveStringExpr(kv.Value, pf.pkg, constMap); ok {
					pol.Description = val
				}
			case "Scopes":
				pol.Scopes = resolveStringSliceExpr(kv.Value, pf.pkg, constMap)
			case "Flags":
				pol.Flags = resolveStringSliceExpr(kv.Value, pf.pkg, constMap)
			}
		}
		key := pol.Scheme + "/" + pol.Code
		if pol.Scheme != "" && pol.Code != "" && !policySeen[key] {
			policySeen[key] = true
			repo.AuthPolicies = append(repo.AuthPolicies, pol)
		}
	}

	ast.Inspect(pf.file, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if sel, ok := cl.Type.(*ast.SelectorExpr); ok {
			if sel.Sel.Name == "AuthSchemeDecl" {
				extractSchemeLit(cl)
				return false
			}
			if sel.Sel.Name == "AuthPolicyDecl" {
				extractPolicyLit(cl)
				return false
			}
		}
		if at, ok := cl.Type.(*ast.ArrayType); ok {
			if sel, ok := at.Elt.(*ast.SelectorExpr); ok {
				if sel.Sel.Name == "AuthSchemeDecl" {
					for _, elt := range cl.Elts {
						if elemLit, ok := elt.(*ast.CompositeLit); ok {
							extractSchemeLit(elemLit)
						}
					}
					return false
				}
				if sel.Sel.Name == "AuthPolicyDecl" {
					for _, elt := range cl.Elts {
						if elemLit, ok := elt.(*ast.CompositeLit); ok {
							extractPolicyLit(elemLit)
						}
					}
					return false
				}
			}
		}
		return true
	})
}

func extractInboxTopics(f *ast.File, pkg string, constMap map[string]string, out map[string]bool) {
	ast.Inspect(f, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Topics" || fn.Body == nil {
			return true
		}
		ast.Inspect(fn.Body, func(inner ast.Node) bool {
			cl, ok := inner.(*ast.CompositeLit)
			if !ok {
				return true
			}
			for _, elt := range cl.Elts {
				if val, ok := resolveStringExpr(elt, pkg, constMap); ok && strings.Contains(val, ".") {
					out[val] = true
				}
			}
			return true
		})
		return false
	})
}

func extractEventConsts(f *ast.File, pkg string, constMap map[string]string, out map[string]bool) {
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				lower := strings.ToLower(name.Name)
				if !strings.HasPrefix(lower, "topic") && !strings.HasPrefix(lower, "event") {
					continue
				}
				if val, ok := resolveStringExpr(vs.Values[i], pkg, constMap); ok && strings.Count(val, ".") >= 2 {
					out[val] = true
				}
			}
		}
	}
}
