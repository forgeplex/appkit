package assembly

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/constant"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/packages"
)

// HTTPMigrationSite keeps unresolved candidates visible. Never put handler
// source, computed request values, or arbitrary expressions in the preview.
type HTTPMigrationSite struct {
	MountCandidate
	Service     string              `json:"service,omitempty"`
	Reason      string              `json:"reason,omitempty"`
	Suggestions []ProtocolReference `json:"suggestions,omitempty"`
}

var httpBuildTags = regexp.MustCompile(`^[a-zA-Z0-9_.]+(,[a-zA-Z0-9_.]+)*$`)

// PlanHTTPMigration is the explicit local developer operation that needs the
// Go type checker. Generation, formatting and independent policy checks stay
// data-only. Recompute the same plan immediately before applying its digest.
func PlanHTTPMigration(ctx context.Context, dir, tags string) (Migration, error) {
	var result Migration
	if tags != "" && !httpBuildTags.MatchString(tags) {
		return result, fmt.Errorf("invalid build tags")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return result, err
	}
	err = workspace.WithReadLock(ctx, dir, func() error {
		m, states, err := readSources(dir)
		if err != nil {
			return err
		}
		if m.Kind != "system" || len(m.Targets) == 0 {
			return fmt.Errorf("HTTP migration requires a system with targets")
		}
		result.Module = m.Module
		generated, err := m.renderFiles()
		if err != nil {
			return err
		}
		sites, err := mountCandidates(dir, generated)
		if err != nil {
			return err
		}
		source := map[string][]byte{}
		inputs := map[string]workspace.File{}
		for _, f := range states {
			inputs[f.Path] = f
		}
		locks := map[string][]byte{}
		for _, name := range []string{"go.mod", "go.sum"} {
			content, f, err := workspace.ReadFile(dir, name, maxFile)
			if err != nil {
				return err
			}
			inputs[name] = f
			locks[name] = content
		}
		groups := map[string][]*HTTPMigrationSite{}
		result.HTTP = make([]HTTPMigrationSite, 0, len(sites))
		for _, site := range sites {
			if !site.AdapterMount() {
				continue
			}
			result.HTTP = append(result.HTTP, HTTPMigrationSite{MountCandidate: site})
			item := &result.HTTP[len(result.HTTP)-1]
			pkg := path.Dir(site.File)
			if !slices.Contains(m.Adapters.Transport, pkg) {
				item.Reason = "not a declared transport adapter"
				continue
			}
			if _, ok := m.packages.adapters[pkg]; ok {
				item.Reason = "existing adapter declaration"
				continue
			}
			if _, ok := source[site.File]; !ok {
				b, f, err := required(dir, site.File)
				if err != nil {
					return err
				}
				source[site.File], inputs[site.File] = b, f
			}
			item.Reason = "inactive build or unsupported statement"
			groups[pkg] = append(groups[pkg], item)
		}
		result.AlreadyApplied = true
		if len(groups) == 0 {
			return nil
		}
		tree, err := workspace.CaptureDirectory(dir, "http")
		if err != nil {
			return err
		}
		overlays := map[string][]byte{}
		for name, data := range source {
			overlays[filepath.Join(dir, name)] = data
		}
		cfg := &packages.Config{Context: ctx, Dir: dir, Mode: packages.LoadSyntax | packages.NeedModule, Overlay: overlays,
			BuildFlags: []string{"-mod=readonly"}, Env: append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOPACKAGESDRIVER=off", "GOPROXY=off", "GONOPROXY=none")}
		if tags != "" {
			cfg.BuildFlags = append(cfg.BuildFlags, "-tags="+tags)
		}
		var patterns []string
		for _, pkg := range slices.Sorted(maps.Keys(groups)) {
			patterns = append(patterns, "./"+pkg)
		}
		loaded, err := packages.Load(cfg, patterns...)
		if err != nil {
			return err
		}
		edits := map[string][]byte{}
		for _, pkg := range loaded {
			key := strings.TrimPrefix(pkg.PkgPath, m.Module+"/")
			if len(groups[key]) == 0 {
				return fmt.Errorf("unexpected transport package %s", pkg.PkgPath)
			}
			for _, e := range pkg.Errors {
				if len(pkg.Syntax) == 0 && strings.Contains(e.Msg, "build constraints exclude all Go files") {
					continue
				}
				return fmt.Errorf("%s: type check before migration: %s", key, e)
			}
			lookup := sync.OnceValue(func() protocolIndex { return indexProtocols(m.Project, pkg, locks["go.mod"], locks["go.sum"]) })
			if err := migratePackage(dir, pkg, key, source, groups[key], edits, lookup); err != nil {
				return err
			}
			if _, ok := edits[key+"/"+adapterFile]; ok {
				readers, err := sourceReaders(dir, key, edits)
				if err != nil {
					return err
				}
				result.SourceReaders = append(result.SourceReaders, readers...)
			}
		}
		if len(edits) == 0 {
			return nil
		}
		for name, data := range edits {
			if _, ok := inputs[name]; !ok {
				_, f, err := workspace.ReadFile(dir, name, maxFile)
				if err != nil {
					return err
				}
				if f.Exists {
					return fmt.Errorf("%s: migration output already exists", name)
				}
				inputs[name] = f
			}
			if strings.HasSuffix(name, ".go") {
				overlays[filepath.Join(dir, name)] = data
			}
		}
		// Check the exact post-edit sources, including newly generated files.
		after, err := packages.Load(cfg, patterns...)
		if err != nil {
			return err
		}
		for _, pkg := range after {
			for _, e := range pkg.Errors {
				if len(pkg.Syntax) == 0 && strings.Contains(e.Msg, "build constraints exclude all Go files") {
					continue
				}
				return fmt.Errorf("%s: type check after migration: %s", pkg.PkgPath, e)
			}
		}
		var changes []workspace.Change
		for _, file := range slices.Sorted(maps.Keys(inputs)) {
			f := inputs[file]
			c := workspace.Change{Path: file, Operation: workspace.OperationAssert}
			if data, ok := edits[file]; ok {
				c.Content = data
				c.Operation, c.Mode = workspace.OperationCreate, 0644
				if f.Exists {
					c.Operation, c.Mode = workspace.OperationUpdate, f.Mode
				}
			}
			changes = append(changes, c)
		}
		plan, err := workspace.BuildPlanWithGuards(dir, changes, []workspace.DirectorySnapshot{tree})
		if err != nil {
			return err
		}
		for _, f := range plan.Preconditions() {
			if inputs[f.Path] != f {
				return fmt.Errorf("%s changed during migration", f.Path)
			}
		}
		result.Plan, result.Digest, result.AlreadyApplied = plan, plan.Digest(), false
		for _, c := range plan.Changes() {
			if c.Operation != workspace.OperationAssert {
				result.Changes = append(result.Changes, c)
			}
		}
		return nil
	})
	return result, err
}

func migratePackage(dir string, pkg *packages.Package, key string, source map[string][]byte, sites []*HTTPMigrationSite, edits map[string][]byte, lookup func() protocolIndex) error {
	var routes []gen.HTTPRoute
	byFile := map[string]*ast.File{}
	for _, f := range pkg.Syntax {
		rel, err := filepath.Rel(dir, pkg.Fset.PositionFor(f.Pos(), false).Filename)
		if err != nil {
			return err
		}
		byFile[filepath.ToSlash(rel)] = f
	}
	for _, file := range slices.Sorted(maps.Keys(byFile)) {
		if _, ok := source[file]; !ok {
			continue
		}
		src := byFile[file]
		if ast.IsGenerated(src) {
			continue
		}
		b, err := rewriteHTTP(pkg, src, source[file], sites, &routes, lookup)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if b != nil {
			edits[file] = b
		}
	}
	if len(routes) == 0 {
		return nil
	}
	name := "http/" + strings.ReplaceAll(key, "/", "-") + ".appkit"
	if _, ok := edits[name]; ok {
		return fmt.Errorf("HTTP file name collision at %s", name)
	}
	dsl, err := gen.RenderAdapter(key, routes)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	set, err := gen.ParseHTTP(name, dsl)
	if err != nil {
		return err
	}
	set.Package = pkg.Name
	body, err := gen.RenderAdapterGo(set)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	out := key + "/" + adapterFile
	edits[name], edits[out] = dsl, mark(out, body)
	return nil
}

// Accept the AppKit method or an adapter with the same exact signature.
// Always retain the original receiver, including local guard wrappers.
func matchesMount(pkg *packages.Package, s *ast.SelectorExpr, n int) bool {
	sel := pkg.TypesInfo.Selections[s]
	if sel == nil || sel.Kind() != types.MethodVal || n != mountArity(s.Sel.Name) || n < 2 {
		return false
	}
	owner := sel.Obj().Pkg()
	if owner == nil {
		return false
	}
	// A host may share a narrow router interface across transport packages.
	// Do not mistake an unrelated dependency's method for a registration.
	localInterface := pkg.Module != nil && manifest.Under(owner.Path(), pkg.Module.Path) && types.IsInterface(sel.Recv())
	if owner.Path() != manifest.Framework && owner != pkg.Types && !localInterface {
		return false
	}
	sig, ok := sel.Type().(*types.Signature)
	if !ok || sig.Variadic() || sig.Results().Len() != 0 || sig.Params().Len() != n {
		return false
	}
	for i := 0; i < n-1; i++ {
		if !types.Identical(sig.Params().At(i).Type(), types.Typ[types.String]) {
			return false
		}
	}
	return types.TypeString(sig.Params().At(n-1).Type(), nil) == "net/http.Handler"
}

func staticRoute(pkg *packages.Package, call *ast.CallExpr, name string) (gen.HTTPRoute, bool) {
	var r gen.HTTPRoute
	var args []string
	for _, a := range call.Args[:len(call.Args)-1] {
		v := pkg.TypesInfo.Types[a].Value
		if v == nil || v.Kind() != constant.String {
			return r, false
		}
		args = append(args, constant.StringVal(v))
	}
	method, url, ok := strings.Cut(args[0], " ")
	if !ok {
		method, url = "ANY", args[0]
	} else if method == "ANY" || strings.ToUpper(method) != method {
		return r, false
	}
	r.Method, r.Path = method, url
	switch name {
	case "MountPublic":
		r.Access.Public = true
	case "MountAuthenticated":
		r.Access.Authenticated = true
	case "MountPermission":
		r.Access.Permission = args[1]
	case "MountAuthScheme":
		r.Access.Scheme, r.Access.Policy = args[1], args[2]
	}
	return r, true
}

// Only fold direct, side-effect-free method values. Leave every other
// handler expression (including closures) evaluated once in its original
// statement and let the binder call its ServeHTTP method unchanged.
func directHTTPMethod(pkg *packages.Package, x ast.Expr) (string, string) {
	conv, ok := x.(*ast.CallExpr)
	if !ok || len(conv.Args) != 1 || !pkg.TypesInfo.Types[conv.Fun].IsType() || types.TypeString(pkg.TypesInfo.TypeOf(conv.Fun), nil) != "net/http.HandlerFunc" {
		return "", ""
	}
	sel, ok := conv.Args[0].(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	id, ok := sel.X.(*ast.Ident)
	m := pkg.TypesInfo.Selections[sel]
	if !ok || m == nil || m.Kind() != types.MethodVal || len(m.Index()) != 1 {
		return "", ""
	}
	if _, ok := pkg.TypesInfo.TypeOf(id).(*types.Pointer); !ok {
		return "", ""
	}
	// A value-receiver method captures a copy at the registration site.
	// Passing its pointer into a group would postpone that copy.
	sig, ok := m.Obj().Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return "", ""
	}
	if _, ok := sig.Recv().Type().(*types.Pointer); !ok {
		return "", ""
	}
	return id.Name, sel.Sel.Name
}

// Preserve comments in place unless they describe this specific route.
func routeDoc(src []byte, start int) (string, int) {
	line := bytes.LastIndexByte(src[:start], '\n')
	if line <= 0 || len(bytes.TrimSpace(src[line:start])) != 0 {
		return "", start
	}
	var lines []string
	for line > 0 {
		prev := bytes.LastIndexByte(src[:line], '\n') + 1
		text := strings.TrimSpace(string(src[prev:line]))
		doc, ok := strings.CutPrefix(text, "// @route ")
		if !ok || strings.TrimSpace(doc) == "" {
			break
		}
		lines = append(lines, strings.TrimSpace(doc))
		start, line = prev, prev-1
	}
	slices.Reverse(lines)
	return strings.Join(lines, "\n"), start
}

func rewriteHTTP(pkg *packages.Package, file *ast.File, source []byte, sites []*HTTPMigrationSite, routes *[]gen.HTTPRoute, lookup func() protocolIndex) ([]byte, error) {
	var out bytes.Buffer
	cursor := 0
	router, receiver, service := "", "", ""
	fileSet := pkg.Fset
	offset := func(p token.Pos) int { return fileSet.PositionFor(p, false).Offset }
	text := func(n ast.Node) string { return string(source[offset(n.Pos()):offset(n.End())]) }
	used := map[string]bool{}
	for _, r := range *routes {
		used[r.Service] = true
	}
	ast.PreorderStack(file, nil, func(n ast.Node, stack []ast.Node) bool {
		stmt, ok := n.(*ast.ExprStmt)
		if !ok {
			return true
		}
		c, ok := stmt.X.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok || !matchesMount(pkg, sel, len(c.Args)) {
			return true
		}
		pos := fileSet.PositionFor(sel.Sel.Pos(), false)
		var site *HTTPMigrationSite
		for _, q := range sites {
			if q.Line == pos.Line && q.Column == pos.Column && q.Call == sel.Sel.Name && path.Base(q.File) == path.Base(filepath.ToSlash(pos.Filename)) {
				site = q
				break
			}
		}
		if site == nil {
			return true
		}
		r, ok := staticRoute(pkg, c, site.Call)
		if !ok {
			site.Reason = "dynamic pattern or access policy"
			if patterns := forwardedPatterns(pkg.TypesInfo, stack, c, site.Call); len(patterns) > 0 {
				site.Suggestions = lookup().match(patterns, site.Call == "MountPublic")
				if len(site.Suggestions) > 0 {
					site.Reason = "review target, listener and module lifecycle before using @expose"
				}
			}
			return true
		}
		target, ok := sel.X.(*ast.Ident)
		if !ok {
			site.Reason = "computed receiver"
			return true
		}
		begin, end := offset(c.Pos()), offset(c.End())
		if begin < cursor {
			return false
		}
		doc, begin := routeDoc(source, begin)
		r.Doc = doc
		handler := c.Args[len(c.Args)-1]
		impl, method := directHTTPMethod(pkg, handler)
		same := impl != "" && impl == receiver && target.Name == router && len(bytes.TrimSpace(source[cursor:begin])) == 0
		if !same {
			name := method
			if name == "" {
				name = "Route"
			}
			initial, n := utf8.DecodeRuneInString(name)
			name = "Bind" + string(unicode.ToUpper(initial)) + name[n:]
			service = name
			for i := 2; used[service] || pkg.Types.Scope().Lookup("mount"+service+"HTTP") != nil; i++ {
				service = name + strconv.Itoa(i)
			}
			used[service] = true
			router, receiver = target.Name, impl
			arg := impl
			if arg == "" {
				arg = text(handler)
			}
			out.Write(source[cursor:begin])
			fmt.Fprintf(&out, "mount%sHTTP(%s,%s)", service, router, arg)
		}
		if method == "" {
			method = "ServeHTTP"
		}
		r.Handler, r.Service = method, service
		*routes = append(*routes, r)
		site.Service, site.Reason = service, ""
		cursor = end
		return false
	})
	if cursor == 0 {
		return nil, nil
	}
	out.Write(source[cursor:])
	return formatMigration(pkg, file, out.Bytes())
}

func formatMigration(pkg *packages.Package, file *ast.File, body []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", body, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	// Remove imports used only by moved constants or method conversions.
	for _, s := range file.Imports {
		alias := ""
		obj := pkg.TypesInfo.Implicits[s]
		if s.Name != nil {
			alias = s.Name.Name
			obj = pkg.TypesInfo.Defs[s.Name]
		}
		if obj == nil || alias == "_" || alias == "." {
			continue
		}
		p, _ := strconv.Unquote(s.Path.Value)
		used := false
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && isIdent(sel.X, obj.Name()) {
				used = true
			}
			return !used
		})
		if !used {
			astutil.DeleteNamedImport(fset, f, alias, p)
		}
	}
	var b bytes.Buffer
	err = format.Node(&b, fset, f)
	return b.Bytes(), err
}

// SourceReader identifies a test that reads a file whose registrations
// move. Never rewrite test assertions or print arbitrary test literals.
type SourceReader struct {
	Test      string `json:"test"`
	Line      int    `json:"line"`
	Source    string `json:"source"`
	Generated string `json:"generated"`
}

func sourceReaders(dir, key string, edits map[string][]byte) ([]SourceReader, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), key)
	if err != nil {
		return nil, err
	}
	var out []SourceReader
	for _, e := range files {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file := path.Join(key, e.Name())
		src, _, err := required(dir, file)
		if err != nil {
			return nil, err
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) != 1 {
				return true
			}
			m, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || m.Sel.Name != "ReadFile" {
				return true
			}
			name := path.Join(key, literalString(c.Args[0]))
			if _, ok := edits[name]; ok && path.Dir(name) == key && strings.HasSuffix(name, ".go") && name != key+"/"+adapterFile {
				out = append(out, SourceReader{Test: file, Line: fset.PositionFor(c.Pos(), false).Line, Source: name, Generated: key + "/" + adapterFile})
			}
			return true
		})
	}
	return out, nil
}
