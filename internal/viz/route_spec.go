package viz

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	pathParamRe      = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)
	sqlCheckAnyRe    = regexp.MustCompile(`(?is)ALTER\s+TABLE\s+(?:ONLY\s+)?(?:"?[a-zA-Z0-9_]+"?\.)?"?([a-zA-Z0-9_]+)"?\s+ADD\s+CONSTRAINT\s+\S+\s+CHECK\s*\((.+?)\);`)
	sqlCheckInlineRe = regexp.MustCompile(`(?is)([a-zA-Z0-9_]+)\s*=\s*ANY\s*\(\s*ARRAY\s*\[([^\]]+)\]`)
	sqlCheckInRe     = regexp.MustCompile(`(?is)\b([a-zA-Z0-9_]+)\s+IN\s*\(([^)]+)\)`)
	sqlSingleLitRe   = regexp.MustCompile(`'([^']+)'`)
	oneofTagRe       = regexp.MustCompile(`oneof=([^,]+)`)
	httpStatusMap    = map[string]int{
		"StatusOK":                  200,
		"StatusCreated":             201,
		"StatusAccepted":            202,
		"StatusNoContent":           204,
		"StatusBadRequest":          400,
		"StatusUnauthorized":        401,
		"StatusForbidden":           403,
		"StatusNotFound":            404,
		"StatusConflict":            409,
		"StatusUnprocessableEntity": 422,
	}
)

type enumIndex struct {
	// byTableCol["checkout_sessions.status"] = ["active", "expired", ...]
	byTableCol map[string][]string
	// byCol["amount_mode"] = ["fixed", "custom"]
	byCol map[string][]string
	// byPrefix["paymentlinkstatus"] = ["active", "paused", ...]
	byPrefix map[string][]string
}

func newEnumIndex() *enumIndex {
	return &enumIndex{
		byTableCol: map[string][]string{},
		byCol:      map[string][]string{},
		byPrefix:   map[string][]string{},
	}
}

func (ei *enumIndex) lookup(entityHint, fieldName string) []string {
	fn := strings.ToLower(strings.TrimSpace(fieldName))
	if fn == "" || fn == "id" || fn == "tenant_id" {
		return nil
	}
	// 1. Exact table + column match based on entity hint (e.g. "Session" -> "checkout_sessions", "PaymentLink" -> "payment_links")
	eh := strings.ToLower(strings.ReplaceAll(entityHint, "_", ""))
	if eh != "" {
		// Check Go const prefix match first (most specific: e.g. paymentlink + amountmode)
		fnCompact := strings.ReplaceAll(fn, "_", "")
		if vals := ei.byPrefix[eh+fnCompact]; len(vals) >= 2 {
			return vals
		}
		// Match SQL table name containing entity hint
		var bestTable string
		for tc, vals := range ei.byTableCol {
			tbl, col, ok := strings.Cut(tc, ".")
			if !ok || col != fn || len(vals) < 2 {
				continue
			}
			tblCompact := strings.ReplaceAll(tbl, "_", "")
			if strings.Contains(tblCompact, eh) || strings.Contains(eh, strings.TrimSuffix(tblCompact, "s")) {
				if bestTable == "" || len(tbl) > len(bestTable) {
					bestTable = tc
				}
			}
		}
		if bestTable != "" {
			return ei.byTableCol[bestTable]
		}
	}

	// 2. Direct Go const prefix match on field name alone (e.g. "amountmode" -> ["fixed", "custom"])
	fnCompact := strings.ReplaceAll(fn, "_", "")
	if vals := ei.byPrefix[fnCompact]; len(vals) >= 2 && len(vals) <= 16 {
		return vals
	}

	// 3. Fallback: unique SQL CHECK constraint on this column across the domain (avoid ambiguous "status" unless single table)
	if vals := ei.byCol[fn]; len(vals) >= 2 && len(vals) <= 16 {
		if fn != "status" && fn != "state" && fn != "type" && fn != "kind" {
			return vals
		}
		// For generic column names, only return if only one table defines it
		count := 0
		for tc := range ei.byTableCol {
			if strings.HasSuffix(tc, "."+fn) {
				count++
			}
		}
		if count == 1 {
			return vals
		}
	}
	return nil
}

// enrichRepoRouteSpecs analyzes HTTP handler bodies, DTO structs, domain const enums, and SQL CHECK constraints
// to populate RouteInfo.Spec (Request/Response fields, optional/required, enum allowed values).
func enrichRepoRouteSpecs(repoDir string, repo *RepoInfo, contracts map[string]*ContractSpec) {
	if len(repo.Routes) == 0 {
		return
	}

	// Assign stable IDs to all routes
	for i := range repo.Routes {
		r := &repo.Routes[i]
		if r.Adapter != "" && r.Surface != "" {
			r.ID = fmt.Sprintf("%s|%s|%s|%s|%s|%s", repo.Name, r.Adapter, r.Service, r.Surface, r.Method, r.Pattern)
		} else if r.Adapter != "" {
			r.ID = fmt.Sprintf("%s|%s|%s|%s|%s", repo.Name, r.Adapter, r.Service, r.Method, r.Pattern)
		} else if r.Surface != "" {
			r.ID = fmt.Sprintf("%s|%s|%s|%s", repo.Name, r.Surface, r.Method, r.Pattern)
		} else {
			r.ID = fmt.Sprintf("%s|%s|%s", repo.Name, r.Method, r.Pattern)
		}
	}

	enums := collectRepoEnums(repoDir)

	// Index all structs and functions in gen/http (and fallback internal/ for system repos like gatewayauth/bff)
	httpIndex := buildHTTPCodeIndex(repoDir, repo.Kind == "system")
	fileCache := map[string][]string{}
	protocols := indexProtocolResponses(repo)

	for i := range repo.Routes {
		r := &repo.Routes[i]
		fnName := extractHandlerFuncName(r.Handler)
		routeDir := r.handlerDir()
		var fd *funcDef
		if dirFuncs := httpIndex.funcsByDir[routeDir]; dirFuncs != nil {
			fd = dirFuncs[fnName]
		}
		if fd == nil && r.Adapter == "" {
			fd = httpIndex.funcs[fnName]
		}
		if b := protocols.match(r); b != nil {
			r.declaredBinding = b
		}
		spec := buildRouteSpec(r, httpIndex, enums, contracts)
		if spec != nil {
			r.Spec = spec
		}
		applyRouteDocAndLint(repoDir, r, fd, httpIndex, enums, contracts, fileCache)
	}
	// Refresh routeGroups so each grouped route carries its enriched Spec & Doc
	repo.RouteGroups = buildRouteGroups(repo.Routes)
}

func collectRepoEnums(repoDir string) *enumIndex {
	ei := newEnumIndex()

	// 1. Parse SQL CHECK constraints from migrations.
	var sqlFiles []string
	if entries, err := os.ReadDir(filepath.Join(repoDir, "db", "migrations")); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
				sqlFiles = append(sqlFiles, filepath.Join(repoDir, "db", "migrations", e.Name()))
			}
		}
	}

	for _, sf := range sqlFiles {
		b, err := os.ReadFile(sf)
		if err != nil {
			continue
		}
		text := string(b)
		// ALTER TABLE ... ADD CONSTRAINT ... CHECK (...)
		for _, m := range sqlCheckAnyRe.FindAllStringSubmatch(text, -1) {
			tbl := strings.ToLower(m[1])
			expr := m[2]
			extractCheckEnumsInto(ei, tbl, expr)
		}
		// Inline CHECK (...) inside CREATE TABLE statements
		for _, stmt := range splitSQLStatements(text) {
			if loc := createTableHeadRe.FindStringSubmatchIndex(stmt); loc != nil {
				hm := createTableHeadRe.FindStringSubmatch(stmt)
				tbl := strings.ToLower(hm[2])
				if body, _, ok := extractParenBody(stmt[loc[1]:]); ok {
					extractCheckEnumsInto(ei, tbl, body)
				}
			}
		}
	}

	// 2. Parse domain Go string constant groups (e.g. PaymentLinkAmountModeFixed = "fixed")
	fset := token.NewFileSet()
	prefixBuckets := map[string][]string{}
	_ = filepath.WalkDir(filepath.Join(repoDir, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "sqlc" || d.Name() == "testdata" {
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
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, sp := range gd.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i >= len(vs.Values) || !name.IsExported() {
						continue
					}
					// Skip permission/topic/error/prefix/alphabet constants
					n := name.Name
					if strings.HasPrefix(n, "Perm") || strings.HasPrefix(n, "Topic") ||
						strings.HasPrefix(n, "Err") || strings.HasPrefix(n, "Event") ||
						strings.HasSuffix(n, "Pattern") || strings.HasSuffix(n, "Prefix") ||
						strings.HasSuffix(n, "Alphabet") {
						continue
					}
					bl, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || bl.Kind != token.STRING {
						continue
					}
					val, err := strconv.Unquote(bl.Value)
					if err != nil || val == "" || len(val) > 40 || strings.Contains(val, "/") || strings.Contains(val, " ") || strings.Contains(val, ":") {
						continue
					}
					prefix := stripLastCamelWord(n)
					if prefix != "" {
						key := strings.ToLower(prefix)
						if !slices.Contains(prefixBuckets[key], val) {
							prefixBuckets[key] = append(prefixBuckets[key], val)
						}
					}
				}
			}
		}
		return nil
	})
	for k, vals := range prefixBuckets {
		if len(vals) >= 2 && len(vals) <= 20 {
			ei.byPrefix[k] = vals
		}
	}

	return ei
}

func extractCheckEnumsInto(ei *enumIndex, tbl, expr string) {
	addVals := func(col string, vals []string) {
		col = strings.ToLower(strings.TrimSpace(col))
		if col == "" || len(vals) < 2 {
			return
		}
		tc := tbl + "." + col
		for _, v := range vals {
			if !slices.Contains(ei.byTableCol[tc], v) {
				ei.byTableCol[tc] = append(ei.byTableCol[tc], v)
			}
			if !slices.Contains(ei.byCol[col], v) {
				ei.byCol[col] = append(ei.byCol[col], v)
			}
		}
	}

	for _, m := range sqlCheckInlineRe.FindAllStringSubmatch(expr, -1) {
		var vals []string
		for _, sm := range sqlSingleLitRe.FindAllStringSubmatch(m[2], -1) {
			vals = append(vals, sm[1])
		}
		addVals(m[1], vals)
	}
	for _, m := range sqlCheckInRe.FindAllStringSubmatch(expr, -1) {
		var vals []string
		for _, sm := range sqlSingleLitRe.FindAllStringSubmatch(m[2], -1) {
			vals = append(vals, sm[1])
		}
		addVals(m[1], vals)
	}
}

func stripLastCamelWord(ident string) string {
	// Split CamelCase words: PaymentLinkAmountModeFixed -> PaymentLinkAmountMode
	var starts []int
	for i := 0; i < len(ident); i++ {
		if ident[i] >= 'A' && ident[i] <= 'Z' {
			if i == 0 || !(ident[i-1] >= 'A' && ident[i-1] <= 'Z') {
				starts = append(starts, i)
			}
		}
	}
	if len(starts) < 2 {
		return ""
	}
	return ident[:starts[len(starts)-1]]
}

type structDef struct {
	name   string
	pkg    string
	doc    string
	fields []rawStructField
}

type rawStructField struct {
	goName   string
	jsonName string
	typeStr  string
	omit     bool
	isPtr    bool
	isPatch  bool
	embedded bool
	validate string
	doc      string
}

type funcDef struct {
	name    string
	pkg     string
	dir     string
	retType string
	decl    *ast.FuncDecl
	fset    *token.FileSet
}

type httpCodeIndex struct {
	structs          map[string]*structDef          // "StructName" and "pkg.StructName"
	funcs            map[string]*funcDef            // "FuncName" and "pkg.FuncName"
	funcsByDir       map[string]map[string]*funcDef // relDir -> funcName -> *funcDef
	ifaceMethods     map[string]string              // "Iface.Method" and "Method" -> return type
	structFieldTypes map[string]string              // "dir.fieldName" and "fieldName" -> type string
	fset             *token.FileSet
}

func buildHTTPCodeIndex(repoDir string, scanAllInternal bool) *httpCodeIndex {
	idx := &httpCodeIndex{
		structs:          map[string]*structDef{},
		funcs:            map[string]*funcDef{},
		funcsByDir:       map[string]map[string]*funcDef{},
		ifaceMethods:     map[string]string{},
		structFieldTypes: map[string]string{},
		fset:             token.NewFileSet(),
	}

	rootDir := filepath.Join(repoDir, "gen", "http")
	if scanAllInternal {
		rootDir = filepath.Join(repoDir, "internal")
	}
	if _, err := os.Stat(rootDir); err != nil {
		return idx
	}

	_ = filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "sqlc" || d.Name() == "testdata" || d.Name() == "postgres" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(idx.fset, path, nil, parser.ParseComments)
		if err != nil {
			return nil
		}
		pkg := f.Name.Name
		relDir, _ := filepath.Rel(repoDir, filepath.Dir(path))
		relDir = filepath.ToSlash(relDir)
		if idx.funcsByDir[relDir] == nil {
			idx.funcsByDir[relDir] = map[string]*funcDef{}
		}

		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, sp := range d.Specs {
					ts, ok := sp.(*ast.TypeSpec)
					if !ok {
						continue
					}
					switch tt := ts.Type.(type) {
					case *ast.StructType:
						if tt.Fields == nil {
							continue
						}
						sd := extractStructDef(ts.Name.Name, pkg, cleanComment(d.Doc), tt, idx.fset)
						idx.structs[sd.name] = sd
						idx.structs[pkg+"."+sd.name] = sd
						// Record field types for dependency/store resolution (e.g. deps.auditlog -> auditlogv1.Service)
						for _, fld := range tt.Fields.List {
							ft := strings.TrimLeft(exprString(idx.fset, fld.Type), "*")
							for _, fn := range fld.Names {
								idx.structFieldTypes[relDir+"."+fn.Name] = ft
								if _, exists := idx.structFieldTypes[fn.Name]; !exists {
									idx.structFieldTypes[fn.Name] = ft
								}
							}
						}
					case *ast.InterfaceType:
						if tt.Methods == nil {
							continue
						}
						for _, m := range tt.Methods.List {
							if len(m.Names) == 0 {
								continue
							}
							ft, ok := m.Type.(*ast.FuncType)
							if !ok || ft.Results == nil || len(ft.Results.List) == 0 {
								continue
							}
							retT := strings.TrimLeft(exprString(idx.fset, ft.Results.List[0].Type), "*")
							if retT != "error" {
								mName := m.Names[0].Name
								idx.ifaceMethods[ts.Name.Name+"."+mName] = retT
								idx.ifaceMethods[pkg+"."+ts.Name.Name+"."+mName] = retT
								if _, exists := idx.ifaceMethods[mName]; !exists {
									idx.ifaceMethods[mName] = retT
								}
							}
						}
					}
				}
			case *ast.FuncDecl:
				if d.Name == nil {
					continue
				}
				retType := ""
				if d.Type != nil && d.Type.Results != nil && len(d.Type.Results.List) > 0 {
					retType = exprString(idx.fset, d.Type.Results.List[0].Type)
				}
				fd := &funcDef{name: d.Name.Name, pkg: pkg, dir: relDir, retType: retType, decl: d, fset: idx.fset}
				idx.funcs[d.Name.Name] = fd
				idx.funcs[pkg+"."+d.Name.Name] = fd
				idx.funcsByDir[relDir][d.Name.Name] = fd
			}
		}
		return nil
	})
	return idx
}

func extractStructDef(name, pkg, doc string, st *ast.StructType, fset *token.FileSet) *structDef {
	sd := &structDef{name: name, pkg: pkg, doc: doc}
	if st == nil || st.Fields == nil {
		return sd
	}
	for _, fld := range st.Fields.List {
		tStr := exprString(fset, fld.Type)
		isPtr := strings.HasPrefix(tStr, "*")
		if len(fld.Names) == 0 {
			sd.fields = append(sd.fields, rawStructField{
				typeStr:  tStr,
				isPtr:    isPtr,
				embedded: true,
			})
			continue
		}
		isPatch := strings.HasPrefix(tStr, "Patch")
		var jsonTag, valTag string
		if fld.Tag != nil {
			if rawTag, uerr := strconv.Unquote(fld.Tag.Value); uerr == nil {
				stTag := reflect.StructTag(rawTag)
				jsonTag = stTag.Get("json")
				valTag = stTag.Get("validate")
			}
		}
		jsonName, omit := parseJSONTag(jsonTag, fld.Names[0].Name)
		if jsonName == "-" {
			continue
		}
		fdoc := cleanComment(fld.Comment)
		if fdoc == "" {
			fdoc = cleanComment(fld.Doc)
		}
		sd.fields = append(sd.fields, rawStructField{
			goName:   fld.Names[0].Name,
			jsonName: jsonName,
			typeStr:  tStr,
			omit:     omit,
			isPtr:    isPtr,
			isPatch:  isPatch,
			validate: valTag,
			doc:      fdoc,
		})
	}
	return sd
}

func parseJSONTag(tag, goName string) (string, bool) {
	if tag == "-" {
		return "-", false
	}
	if tag == "" {
		return goName, false
	}
	parts := strings.Split(tag, ",")
	name := parts[0]
	if name == "" {
		name = goName
	}
	omit := false
	for _, p := range parts[1:] {
		if p == "omitempty" || p == "omitzero" {
			omit = true
		}
	}
	return name, omit
}

func cleanComment(cg *ast.CommentGroup) string {
	if cg == nil {
		return ""
	}
	s := strings.TrimSpace(cg.Text())
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 140 {
		s = s[:139] + "…"
	}
	return s
}

func (r *RouteInfo) looksLikeProbe() bool {
	return strings.Contains(r.Handler, "ProbeHandler") || strings.HasSuffix(r.Pattern, "/ping")
}

func buildRouteSpec(r *RouteInfo, idx *httpCodeIndex, enums *enumIndex, contracts map[string]*ContractSpec) *RouteSpec {
	if b := r.declaredBinding; b != nil && b.Adapter != "" && len(b.Responses) > 0 {
		return adapterSpec(b)
	}
	spec := &RouteSpec{}

	// 1. Path params from route pattern {id}, {slug}, {token}
	pathSeen := map[string]bool{}
	for _, m := range pathParamRe.FindAllStringSubmatch(r.Pattern, -1) {
		pName := m[1]
		if !pathSeen[pName] {
			pathSeen[pName] = true
			spec.PathParams = append(spec.PathParams, RouteField{
				Name:     pName,
				Type:     inferParamType(pName),
				Required: true,
				Optional: false,
			})
		}
	}

	// Preserve path parameters on declared protocols. Do not guess an RPC
	// package from the access mode or a probe response from the URL suffix.
	probe := r.looksLikeProbe()
	if (r.Security == "internal-service" || probe) && r.protocolResponse() {
		return spec
	}

	// 2. Internal service contract mount (e.g. /internal/v1/checkout/)
	if r.Security == "internal-service" {
		for pkg, c := range contracts {
			if c.System == r.Domain || strings.Contains(r.Pattern, "/"+c.System+"/") {
				spec.ContractPkg = pkg
				spec.Notes = append(spec.Notes, fmt.Sprintf("AppKit internal contract HTTP endpoint (%s, %d RPC methods)", pkg, len(c.Methods)))
				break
			}
		}
		spec.ResponseStatus = 200
		return spec
	}

	// 3. Probe / ping route
	if probe {
		spec.ResponseStatus = 200
		spec.ResponseType = "ProbeResponse"
		spec.ResponseBody = []RouteField{
			{Name: "status", Type: "string", Required: true, Optional: false, EnumValues: []string{"ok"}},
		}
		spec.Notes = append(spec.Notes, "Stateless liveness probe endpoint")
		return spec
	}

	// 4. Locate handler function in AST by Handler name, preferring the same directory as the route file
	fnName := extractHandlerFuncName(r.Handler)
	routeDir := r.handlerDir()
	var fd *funcDef
	if dirFuncs := idx.funcsByDir[routeDir]; dirFuncs != nil {
		fd = dirFuncs[fnName]
	}
	if fd == nil && r.Adapter == "" {
		fd = idx.funcs[fnName]
	}
	if fd == nil || fd.decl == nil || fd.decl.Body == nil {
		if len(spec.PathParams) > 0 {
			return spec
		}
		return nil
	}

	entityHint := inferEntityHint(fnName, r.Pattern)
	analyzeHandlerBody(fd, r, spec, idx, enums, contracts, entityHint, pathSeen)

	if len(spec.PathParams) == 0 && len(spec.QueryParams) == 0 &&
		spec.RequestType == "" && spec.ResponseType == "" && len(spec.ResponseBody) == 0 {
		return nil
	}
	return spec
}

func extractHandlerFuncName(handlerExpr string) string {
	s := strings.TrimSpace(handlerExpr)
	// Unwrap wrappers like http.HandlerFunc(h.handleCreate), h.refundChecker(Perm, h.handleApprove)
	if idx := strings.Index(s, "refundChecker("); idx >= 0 {
		inner := s[idx+len("refundChecker("):]
		if comma := strings.LastIndex(inner, ","); comma >= 0 {
			inner = inner[comma+1:]
		}
		if end := strings.Index(inner, ")"); end >= 0 {
			s = strings.TrimSpace(inner[:end])
		}
	}
	for _, wrap := range []string{"http.HandlerFunc(", "HandlerFunc(", "withAuth(", "requirePerm("} {
		if idx := strings.Index(s, wrap); idx >= 0 {
			inner := s[idx+len(wrap):]
			if end := strings.IndexAny(inner, ",)"); end >= 0 {
				s = strings.TrimSpace(inner[:end])
			}
		}
	}
	if idx := strings.Index(s, "("); idx >= 0 {
		s = s[:idx]
	}
	if dot := strings.LastIndex(s, "."); dot >= 0 {
		s = s[dot+1:]
	}
	return strings.TrimSpace(s)
}

func inferEntityHint(fnName, pattern string) string {
	// Prefer the declared type, then the final literal route segment.
	name := strings.TrimSuffix(strings.TrimSuffix(fnName, "Request"), "Response")
	for _, prefix := range []string{"Handle", "Create", "Get", "Update", "List", "Delete", "New"} {
		name = strings.TrimPrefix(name, prefix)
	}
	if name != "" && name != fnName {
		return strings.ToLower(name)
	}
	parts := strings.Split(strings.Trim(pattern, "/"), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if len(parts[i]) > 0 && !strings.HasPrefix(parts[i], "{") {
			return strings.ReplaceAll(strings.ToLower(parts[i]), "-", "")
		}
	}
	return ""
}

func analyzeHandlerBody(
	fd *funcDef,
	r *RouteInfo,
	spec *RouteSpec,
	idx *httpCodeIndex,
	enums *enumIndex,
	contracts map[string]*ContractSpec,
	entityHint string,
	pathSeen map[string]bool,
) {
	// Track local variable declarations: varName -> typeName (including inline anonymous structs)
	localVars := map[string]string{}
	inlineStructs := map[string]*structDef{}
	querySeen := map[string]bool{}
	addQuery := func(name, typ string, required bool, doc string) {
		if name == "" || querySeen[name] {
			return
		}
		querySeen[name] = true
		spec.QueryParams = append(spec.QueryParams, RouteField{
			Name:       name,
			Type:       typ,
			Required:   required,
			Optional:   !required,
			EnumValues: enums.lookup(entityHint, name),
			Doc:        doc,
		})
	}

	// Pass 1: collect local var types & short var assignments
	ast.Inspect(fd.decl.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ValueSpec:
			if node.Type != nil {
				if st, isAnon := node.Type.(*ast.StructType); isAnon {
					for _, name := range node.Names {
						key := "__inline_" + name.Name
						inlineStructs[key] = extractStructDef("RequestBody", fd.pkg, "", st, fd.fset)
						localVars[name.Name] = key
					}
				} else {
					tStr := strings.TrimLeft(exprString(fd.fset, node.Type), "*")
					for _, name := range node.Names {
						localVars[name.Name] = tStr
					}
				}
			}
		case *ast.AssignStmt:
			for i, lhs := range node.Lhs {
				if i >= len(node.Rhs) {
					continue
				}
				id, ok := lhs.(*ast.Ident)
				if !ok {
					continue
				}
				if tStr := inferExprTypeName(node.Rhs[i], fd.fset, fd.dir, idx, localVars, contracts); tStr != "" {
					localVars[id.Name] = tStr
				}
			}
		}
		return true
	})

	resolveReqStruct := func(tName string, allOpt bool) {
		if sd, ok := inlineStructs[tName]; ok {
			spec.RequestType = "JSON Body"
			spec.RequestBody = expandStructDefFields(sd, idx, enums, contracts, entityHint, true, allOpt, 0)
			return
		}
		if fields, ok := expandAnyTypeFields(tName, idx, enums, contracts, entityHint, true, allOpt, 0); ok {
			spec.RequestType = tName
			spec.RequestBody = fields
		}
	}

	// Pass 2: inspect calls for decodeJSON / Query / PathValue / writeJSON
	ast.Inspect(fd.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		// Bare function call: decodeJSON, decodeJSONBody, decodeOptionalJSON, decodeV1JSON, unmarshalGatewayBody, writeJSON, etc.
		if id, ok := call.Fun.(*ast.Ident); ok {
			switch id.Name {
			case "decodeJSON", "decodeJSONBody", "decodeOptionalJSON", "decodeBody", "decodeRequest", "readJSON", "decodeV1JSON", "unmarshalGatewayBody":
				if id.Name == "decodeOptionalJSON" {
					spec.RequestOptBody = true
					spec.Notes = appendUnique(spec.Notes, "JSON body is optional (empty body accepted)")
				}
				if spec.RequestType == "" {
					for i := len(call.Args) - 1; i >= 0; i-- {
						if tName := unwrapAddrVarType(call.Args[i], localVars); tName != "" {
							resolveReqStruct(tName, r.Method == "PATCH" || spec.RequestOptBody)
							break
						}
					}
				}
			case "parseListParams", "parsePagination", "parsePageParams":
				addQuery("read_all", "bool", false, "Read across tenants (requires read_all permission)")
				addQuery("limit", "int", false, "Page size limit")
				addQuery("offset", "int", false, "Pagination offset")
			case "queryLimitOffset", "parseLimitOffset":
				addQuery("limit", "int", false, "Page size limit")
				addQuery("offset", "int", false, "Pagination offset")
			case "writeJSON", "writeJSONResponse", "respondJSON", "WriteGatewayJSON", "writeGatewayJSON":
				extractWriteJSON(call, fd.fset, fd.dir, idx, localVars, enums, contracts, entityHint, spec)
			case "writeFlatWaveObject":
				// writeFlatWaveObject(w, status, obj, objectType, metadata)
				if len(call.Args) >= 3 {
					synth := &ast.CallExpr{Fun: call.Fun, Args: []ast.Expr{call.Args[0], call.Args[1], call.Args[2]}}
					extractWriteJSON(synth, fd.fset, fd.dir, idx, localVars, enums, contracts, entityHint, spec)
				}
			}
			return true
		}

		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		method := sel.Sel.Name

		switch method {
		case "PathValue":
			if len(call.Args) == 1 {
				if pName, ok := literalString(call.Args[0]); ok && !pathSeen[pName] {
					pathSeen[pName] = true
					spec.PathParams = append(spec.PathParams, RouteField{
						Name: pName, Type: inferParamType(pName), Required: true, Optional: false,
					})
				}
			}
		case "Get":
			// Match q.Get("foo") or r.URL.Query().Get("foo")
			recv := exprString(fd.fset, sel.X)
			if strings.Contains(recv, "Query") || recv == "q" || recv == "query" || recv == "params" {
				if len(call.Args) == 1 {
					if qName, ok := literalString(call.Args[0]); ok {
						// A lookup alone does not establish a validation requirement.
						addQuery(qName, inferParamType(qName), false, "")
					}
				}
			}
		case "Decode":
			if len(call.Args) == 1 && spec.RequestType == "" {
				if tName := unwrapAddrVarType(call.Args[0], localVars); tName != "" {
					resolveReqStruct(tName, r.Method == "PATCH")
				}
			}
		case "WriteJSON", "JSON", "WriteGatewayJSON":
			extractWriteJSON(call, fd.fset, fd.dir, idx, localVars, enums, contracts, entityHint, spec)
		case "WriteHeader":
			if len(call.Args) == 1 && spec.ResponseStatus == 0 {
				spec.ResponseStatus = parseHTTPStatus(call.Args[0], fd.fset)
			}
		}
		return true
	})

	// Fallback: if RequestType still empty on POST/PUT/PATCH, check local var named "req"
	if spec.RequestType == "" && (r.Method == "POST" || r.Method == "PUT" || r.Method == "PATCH") {
		if tName, ok := localVars["req"]; ok && (idx.structs[tName] != nil || inlineStructs[tName] != nil) {
			resolveReqStruct(tName, r.Method == "PATCH")
		}
	}

	// Default response status if response body was found
	if spec.ResponseStatus == 0 && (spec.ResponseType != "" || len(spec.ResponseBody) > 0) {
		if r.Method == "POST" {
			spec.ResponseStatus = 201
		} else {
			spec.ResponseStatus = 200
		}
	}
}

func extractWriteJSON(
	call *ast.CallExpr,
	fset *token.FileSet,
	dir string,
	idx *httpCodeIndex,
	localVars map[string]string,
	enums *enumIndex,
	contracts map[string]*ContractSpec,
	entityHint string,
	spec *RouteSpec,
) {
	// Supports both writeJSON(w, status, payload) and writeJSON(log, w, status, payload)
	if len(call.Args) < 3 {
		return
	}
	statusArg := call.Args[len(call.Args)-2]
	payload := call.Args[len(call.Args)-1]

	status := parseHTTPStatus(statusArg, fset)
	if status >= 200 && status < 300 {
		spec.ResponseStatus = status
	} else if status >= 400 {
		return
	}

	// Handle gwcommon.BuildListResponse(items, ...) / BuildCursorListResponse(items, ...)
	if pCall, ok := payload.(*ast.CallExpr); ok && len(spec.ResponseBody) == 0 {
		fnName := exprString(fset, pCall.Fun)
		if dot := strings.LastIndex(fnName, "."); dot >= 0 {
			fnName = fnName[dot+1:]
		}
		if (fnName == "BuildListResponse" || fnName == "BuildCursorListResponse") && len(pCall.Args) >= 1 {
			dataType := "[]object"
			var children []RouteField
			if inferred := inferExprTypeName(pCall.Args[0], fset, dir, idx, localVars, contracts); inferred != "" {
				dataType = inferred
				elem := strings.TrimPrefix(strings.TrimPrefix(inferred, "[]"), "*")
				if ch, ok := expandAnyTypeFields(elem, idx, enums, contracts, entityHint, false, false, 1); ok {
					children = ch
				}
			}
			spec.ResponseType = "ListResponse"
			spec.ResponseBody = []RouteField{
				{Name: "object", Type: "string", Required: true, Optional: false, EnumValues: []string{"list"}},
				{Name: "data", Type: formatFriendlyGoType(dataType), Required: true, Optional: false, Children: children},
				{Name: "has_more", Type: "bool", Required: true, Optional: false},
			}
			if fnName == "BuildCursorListResponse" {
				spec.ResponseBody = append(spec.ResponseBody, RouteField{
					Name: "next_cursor", Type: "string", Required: false, Optional: true,
				})
			}
			return
		}
	}

	if tName := inferExprTypeName(payload, fset, dir, idx, localVars, contracts); tName != "" {
		clean := strings.TrimLeft(tName, "*")
		if strings.HasPrefix(clean, "[]") {
			elem := strings.TrimPrefix(clean, "[]")
			if fields, ok := expandAnyTypeFields(elem, idx, enums, contracts, entityHint, false, false, 0); ok {
				spec.ResponseType = clean
				spec.ResponseBody = fields
				return
			}
		}
		if fields, ok := expandAnyTypeFields(clean, idx, enums, contracts, entityHint, false, false, 0); ok {
			spec.ResponseType = clean
			spec.ResponseBody = fields
			return
		}
	}

	// Handle inline anonymous struct literal struct{ ... }{ ... } or map[string]any{ ... }
	if cl, ok := payload.(*ast.CompositeLit); ok {
		if st, isStruct := cl.Type.(*ast.StructType); isStruct && st.Fields != nil && len(spec.ResponseBody) == 0 {
			sd := extractStructDef("ResponseBody", "", "", st, fset)
			fields := expandStructDefFields(sd, idx, enums, contracts, entityHint, false, false, 0)
			if len(fields) > 0 {
				spec.ResponseType = "object"
				spec.ResponseBody = fields
				return
			}
		}
		if _, isMap := cl.Type.(*ast.MapType); isMap && len(spec.ResponseBody) == 0 {
			spec.ResponseType = "object"
			for _, elt := range cl.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					if k, ok := literalString(kv.Key); ok {
						ft := "any"
						var children []RouteField
						if inferred := inferExprTypeName(kv.Value, fset, dir, idx, localVars, contracts); inferred != "" {
							ft = inferred
							elem := strings.TrimPrefix(strings.TrimPrefix(inferred, "[]"), "*")
							if ch, ok := expandAnyTypeFields(elem, idx, enums, contracts, entityHint, false, false, 1); ok {
								children = ch
							}
						} else if bl, ok := kv.Value.(*ast.BasicLit); ok {
							switch bl.Kind {
							case token.STRING:
								ft = "string"
							case token.INT:
								ft = "int"
							case token.FLOAT:
								ft = "number"
							}
						} else if id, ok := kv.Value.(*ast.Ident); ok && (id.Name == "true" || id.Name == "false") {
							ft = "bool"
						}
						spec.ResponseBody = append(spec.ResponseBody, RouteField{
							Name: k, Type: ft, Required: true, Optional: false, Children: children,
						})
					}
				}
			}
		}
	}
}

func inferExprTypeName(
	expr ast.Expr,
	fset *token.FileSet,
	dir string,
	idx *httpCodeIndex,
	localVars map[string]string,
	contracts map[string]*ContractSpec,
) string {
	switch e := expr.(type) {
	case *ast.Ident:
		if t, ok := localVars[e.Name]; ok {
			return t
		}
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return inferExprTypeName(e.X, fset, dir, idx, localVars, contracts)
		}
	case *ast.CompositeLit:
		if e.Type != nil {
			return strings.TrimLeft(exprString(fset, e.Type), "*")
		}
	case *ast.CallExpr:
		switch fn := e.Fun.(type) {
		case *ast.Ident:
			if fn.Name == "make" && len(e.Args) >= 1 {
				return strings.TrimLeft(exprString(fset, e.Args[0]), "*")
			}
			if dirFuncs := idx.funcsByDir[dir]; dirFuncs != nil {
				if fd, ok := dirFuncs[fn.Name]; ok && fd.retType != "" {
					return strings.TrimLeft(fd.retType, "*")
				}
			}
			if fd, ok := idx.funcs[fn.Name]; ok && fd.retType != "" {
				return strings.TrimLeft(fd.retType, "*")
			}
		case *ast.SelectorExpr:
			methodName := fn.Sel.Name
			// 1. Check contract RPC call by argument type: deps.auditlog.Query(ctx, auditlogv1.QueryRequest{...})
			for _, arg := range e.Args {
				if argT := inferExprTypeName(arg, fset, dir, idx, localVars, contracts); argT != "" {
					if pkg, _, ok := strings.Cut(argT, "."); ok {
						if c, exists := contracts[pkg]; exists {
							for _, m := range c.Methods {
								if m.Name == methodName {
									return pkg + "." + methodName + "Response"
								}
							}
						}
					}
				}
			}
			// 2. Check receiver field type: e.g. deps.auditlog.Query -> auditlogv1.Service -> auditlogv1.QueryResponse
			if recvSel, ok := fn.X.(*ast.SelectorExpr); ok {
				fieldName := recvSel.Sel.Name
				recvType := idx.structFieldTypes[dir+"."+fieldName]
				if recvType == "" {
					recvType = idx.structFieldTypes[fieldName]
				}
				if recvType != "" {
					if pkg, _, ok := strings.Cut(recvType, "."); ok {
						if c, exists := contracts[pkg]; exists {
							for _, m := range c.Methods {
								if m.Name == methodName {
									return pkg + "." + methodName + "Response"
								}
							}
						}
					}
					if ret, ok := idx.ifaceMethods[recvType+"."+methodName]; ok {
						return ret
					}
					if _, shortT, ok := strings.Cut(recvType, "."); ok {
						if ret, ok := idx.ifaceMethods[shortT+"."+methodName]; ok {
							return ret
						}
					}
				}
			}
			// 3. Local method / helper function
			if dirFuncs := idx.funcsByDir[dir]; dirFuncs != nil {
				if fd, ok := dirFuncs[methodName]; ok && fd.retType != "" {
					return strings.TrimLeft(fd.retType, "*")
				}
			}
			if fd, ok := idx.funcs[methodName]; ok && fd.retType != "" {
				return strings.TrimLeft(fd.retType, "*")
			}
			if ret, ok := idx.ifaceMethods[methodName]; ok {
				return ret
			}
		}
	}
	return ""
}

// expandAnyTypeFields resolves either a local Go struct (including pkg.Struct) or a contract.yaml Method Response / Type.
func expandAnyTypeFields(
	typeName string,
	idx *httpCodeIndex,
	enums *enumIndex,
	contracts map[string]*ContractSpec,
	entityHint string,
	isRequest bool,
	allOptional bool,
	depth int,
) ([]RouteField, bool) {
	if depth > 2 {
		return nil, false
	}
	clean := strings.TrimLeft(typeName, "*")
	if sd := idx.structs[clean]; sd != nil {
		return expandStructDefFields(sd, idx, enums, contracts, entityHint, isRequest, allOptional, depth), true
	}
	// Strip package prefix if local struct registered under short name (e.g. bffstore.WebhookConfig -> WebhookConfig)
	if pkg, shortName, ok := strings.Cut(clean, "."); ok {
		if sd := idx.structs[shortName]; sd != nil {
			return expandStructDefFields(sd, idx, enums, contracts, entityHint, isRequest, allOptional, depth), true
		}
		// Check contract.yaml methods & shared types!
		if c, exists := contracts[pkg]; exists {
			if strings.HasSuffix(shortName, "Response") || strings.HasSuffix(shortName, "Reply") {
				mName := strings.TrimSuffix(strings.TrimSuffix(shortName, "Response"), "Reply")
				for _, m := range c.Methods {
					if m.Name == mName {
						return convertContractFields(m.Response, c, enums, false, depth), true
					}
				}
			}
			if strings.HasSuffix(shortName, "Request") {
				mName := strings.TrimSuffix(shortName, "Request")
				for _, m := range c.Methods {
					if m.Name == mName {
						return convertContractFields(m.Request, c, enums, true, depth), true
					}
				}
			}
			for _, ct := range c.Types {
				if ct.Name == shortName {
					return convertContractFields(ct.Fields, c, enums, isRequest, depth), true
				}
			}
		}
	}
	return nil, false
}

func convertContractFields(fields []ContractField, c *ContractSpec, enums *enumIndex, isRequest bool, depth int) []RouteField {
	if depth > 2 {
		return nil
	}
	typeMap := map[string]ContractType{}
	for _, ct := range c.Types {
		typeMap[ct.Name] = ct
	}
	out := make([]RouteField, 0, len(fields))
	for _, f := range fields {
		req := f.Required
		if !isRequest {
			req = true // contract response fields are present unless optional
		}
		rf := RouteField{
			Name:       f.Name,
			Type:       f.Type,
			Required:   req,
			Optional:   !req,
			EnumValues: enums.lookup(c.System, f.Name),
		}
		elem := strings.TrimPrefix(strings.TrimPrefix(f.Type, "[]"), "*")
		if nested, ok := typeMap[elem]; ok {
			rf.Children = convertContractFields(nested.Fields, c, enums, isRequest, depth+1)
		}
		out = append(out, rf)
	}
	return out
}

func unwrapAddrVarType(expr ast.Expr, localVars map[string]string) string {
	if ue, ok := expr.(*ast.UnaryExpr); ok && ue.Op == token.AND {
		if id, ok := ue.X.(*ast.Ident); ok {
			return localVars[id.Name]
		}
	}
	if id, ok := expr.(*ast.Ident); ok {
		return localVars[id.Name]
	}
	return ""
}

func expandStructFields(
	typeName string,
	idx *httpCodeIndex,
	enums *enumIndex,
	contracts map[string]*ContractSpec,
	entityHint string,
	isRequest bool,
	allOptional bool,
	depth int,
) []RouteField {
	if depth > 2 {
		return nil
	}
	clean := strings.TrimLeft(typeName, "*")
	sd := idx.structs[clean]
	if sd == nil {
		return nil
	}
	return expandStructDefFields(sd, idx, enums, contracts, entityHint, isRequest, allOptional, depth)
}

func expandStructDefFields(
	sd *structDef,
	idx *httpCodeIndex,
	enums *enumIndex,
	contracts map[string]*ContractSpec,
	entityHint string,
	isRequest bool,
	allOptional bool,
	depth int,
) []RouteField {
	if sd == nil || depth > 2 {
		return nil
	}
	clean := sd.name

	// Refine entity hint from struct name (e.g. CreatePaymentLinkRequest -> paymentlink)
	structEntity := entityHint
	if h := inferEntityHint(sd.name, ""); h != "" {
		structEntity = h
	}

	out := make([]RouteField, 0, len(sd.fields))
	for _, f := range sd.fields {
		if f.embedded {
			embType := strings.TrimLeft(f.typeStr, "*")
			if embType != clean {
				if idx.structs[embType] != nil {
					embFields := expandStructFields(embType, idx, enums, contracts, structEntity, isRequest, allOptional || f.isPtr, depth+1)
					out = append(out, embFields...)
				} else if embFields, ok := expandAnyTypeFields(embType, idx, enums, contracts, structEntity, isRequest, allOptional || f.isPtr, depth+1); ok {
					out = append(out, embFields...)
				}
			}
			continue
		}
		isOpt := allOptional || f.omit || f.isPtr || f.isPatch
		if strings.Contains(f.validate, "required") {
			isOpt = false
		}
		// For Response structs, fields without omitempty are always returned (required=true)
		if !isRequest {
			isOpt = f.omit
		}

		// Allowed / enum values
		var ev []string
		if m := oneofTagRe.FindStringSubmatch(f.validate); len(m) == 2 {
			ev = strings.Fields(m[1])
		}
		if len(ev) == 0 {
			ev = enums.lookup(structEntity, f.jsonName)
		}

		rf := RouteField{
			Name:       f.jsonName,
			Type:       formatFriendlyGoType(f.typeStr),
			Required:   !isOpt,
			Optional:   isOpt,
			Nullable:   f.isPtr || f.isPatch,
			EnumValues: ev,
			Doc:        f.doc,
		}

		// Recursively expand nested DTO struct (either Struct, *Struct, or []Struct)
		nested := strings.TrimPrefix(strings.TrimPrefix(f.typeStr, "[]"), "*")
		if nested != clean && idx.structs[nested] != nil {
			rf.Children = expandStructFields(nested, idx, enums, contracts, structEntity, isRequest, false, depth+1)
		}

		out = append(out, rf)
	}
	return out
}

func formatFriendlyGoType(t string) string {
	switch t {
	case "time.Time":
		return "timestamp"
	case "*time.Time":
		return "timestamp | null"
	case "PatchTime":
		return "timestamp | null"
	case "PatchInt":
		return "int | null"
	case "DecimalString":
		return "decimal (string|number)"
	case "json.RawMessage":
		return "json"
	default:
		return t
	}
}

func parseHTTPStatus(expr ast.Expr, fset *token.FileSet) int {
	if bl, ok := expr.(*ast.BasicLit); ok && bl.Kind == token.INT {
		n, _ := strconv.Atoi(bl.Value)
		return n
	}
	if sel, ok := expr.(*ast.SelectorExpr); ok {
		if code, exists := httpStatusMap[sel.Sel.Name]; exists {
			return code
		}
	}
	s := exprString(fset, expr)
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return 0
}

func literalString(expr ast.Expr) (string, bool) {
	if bl, ok := expr.(*ast.BasicLit); ok && bl.Kind == token.STRING {
		v, err := strconv.Unquote(bl.Value)
		return v, err == nil
	}
	return "", false
}

func inferParamType(name string) string {
	l := strings.ToLower(name)
	switch {
	case l == "limit" || l == "offset" || strings.HasSuffix(l, "_days") || strings.HasSuffix(l, "_seconds"):
		return "int"
	case l == "read_all" || strings.HasPrefix(l, "is_") || strings.HasPrefix(l, "include_") || strings.HasPrefix(l, "has_"):
		return "bool"
	case strings.HasSuffix(l, "_at") || l == "from" || l == "to" || l == "since":
		return "timestamp"
	default:
		return "string"
	}
}

func appendUnique(list []string, s string) []string {
	if !slices.Contains(list, s) {
		return append(list, s)
	}
	return list
}
