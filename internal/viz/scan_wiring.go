package viz

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
)

func extractModuleWiring(
	fset *token.FileSet,
	pf *parsedGoFile,
	repo *RepoInfo,
	constMap map[string]string,
	isModuleFile bool,
	provideSeen map[string]bool,
	consumeSeen map[string]bool,
	routeSeen map[string]bool,
	surfaceMap map[string]*SurfaceInfo,
	healthSeen map[string]bool,
	workerSeen map[string]bool,
	subTopicSet map[string]bool,
	pubTopicSet map[string]bool,
) {
	surfaceVars, surfaceParams := collectSurfaceVars(pf.file, pf.pkg, constMap)
	ast.Inspect(pf.file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		pos := fset.Position(call.Pos())

		funExpr := call.Fun
		var typeArgs []ast.Expr
		switch fe := funExpr.(type) {
		case *ast.IndexExpr:
			funExpr = fe.X
			typeArgs = []ast.Expr{fe.Index}
		case *ast.IndexListExpr:
			funExpr = fe.X
			typeArgs = fe.Indices
		}

		// Handle identifier calls like resolveOptional[invoicev1.Service](r) and custom route mount wrappers:
		// mountAdmin(pattern, perm, fn), mountAgent(pattern, perm, fn), mount(pattern, perm, fn), personal mount(http.MethodGet, "/me/...", fn)
		if id, ok := funExpr.(*ast.Ident); ok {
			low := strings.ToLower(id.Name)
			if strings.Contains(low, "resolveoptional") && len(typeArgs) > 0 {
				tStr := exprString(fset, typeArgs[0])
				if !isGenericTypeParam(tStr) {
					key := "opt|" + tStr
					if !consumeSeen[key] {
						consumeSeen[key] = true
						repo.Consumes = append(repo.Consumes, BindingInfo{
							Kind: "ResolveOptional", Type: tStr, Optional: true, File: pf.rel, Line: pos.Line,
						})
					}
				}
				return true
			}
			switch id.Name {
			case "mountAdmin", "mountAgent", "mountMerchant", "mountPerm", "mountRoute", "mount":
				if len(call.Args) >= 3 {
					// Form A: mountAdmin("GET /bff/admin/v1/...", Perm..., h.handle...)
					if rawPat, ok := resolveStringExpr(call.Args[0], pf.pkg, constMap); ok {
						httpMethod, cleanPat := splitHTTPPattern(rawPat)
						if strings.HasPrefix(cleanPat, "/") {
							permRaw := exprString(fset, call.Args[1])
							perm := permRaw
							if v, ok := resolveStringExpr(call.Args[1], pf.pkg, constMap); ok {
								perm = v
							}
							handlerExpr := shortHandlerName(fset, call.Args[2])
							rkey := "permission|" + httpMethod + "|" + cleanPat + "|" + perm
							if !routeSeen[rkey] {
								routeSeen[rkey] = true
								repo.Routes = append(repo.Routes, RouteInfo{
									Repo:       repo.Name,
									Domain:     inferRouteDomain(repo, pf.rel),
									Category:   repo.Category,
									Group:      routePrefixGroup(cleanPat),
									Method:     httpMethod,
									Pattern:    cleanPat,
									Handler:    handlerExpr,
									Security:   "permission",
									Permission: perm,
									PermRaw:    permRaw,
									File:       pf.rel,
									Line:       pos.Line,
								})
							}
						}
					} else if methodConst := parseHTTPMethodConst(call.Args[0]); methodConst != "" {
						// Form B (personal.go): mount(http.MethodGet, "/me/profile", h.handleGetProfile)
						if subPath, ok := resolveStringExpr(call.Args[1], pf.pkg, constMap); ok && strings.HasPrefix(subPath, "/") {
							cleanPat := "/bff/{portal}/v1" + subPath
							handlerExpr := shortHandlerName(fset, call.Args[2])
							rkey := "auth|" + methodConst + "|" + cleanPat + "|"
							if !routeSeen[rkey] {
								routeSeen[rkey] = true
								repo.Routes = append(repo.Routes, RouteInfo{
									Repo:     repo.Name,
									Domain:   inferRouteDomain(repo, pf.rel),
									Category: repo.Category,
									Group:    routePrefixGroup(cleanPat),
									Method:   methodConst,
									Pattern:  cleanPat,
									Handler:  handlerExpr,
									Security: "auth",
									File:     pf.rel,
									Line:     pos.Line,
								})
							}
						}
					}
				}
			}
			return true
		}

		sel, ok := funExpr.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkgOrRecv := ""
		if xid, ok := sel.X.(*ast.Ident); ok {
			pkgOrRecv = xid.Name
		}
		method := sel.Sel.Name

		if pkgOrRecv == "outbox" {
			if method == "NewPublisher" {
				repo.Features.HasOutboxPublisher = true
			} else if method == "NewRelay" {
				repo.Features.HasOutboxRelay = true
			}
		}
		if pkgOrRecv == "pgtx" && method == "VerifyTenantRLS" {
			repo.Features.HasVerifyTenantRLS = true
		}
		if method == "Publish" && len(call.Args) >= 2 {
			if val, ok := resolveStringExpr(call.Args[1], pf.pkg, constMap); ok && strings.Count(val, ".") >= 2 {
				pubTopicSet[val] = true
			}
		}

		if pkgOrRecv == "appkit" {
			switch method {
			case "Surface":
				if len(call.Args) >= 1 {
					if sname, ok := resolveStringExpr(call.Args[0], pf.pkg, constMap); ok && sname != "" {
						addr := ""
						if len(call.Args) >= 2 {
							if v, ok := resolveStringExpr(call.Args[1], pf.pkg, constMap); ok {
								addr = v
							} else {
								rawAddr := strings.TrimSpace(exprString(fset, call.Args[1]))
								if len(rawAddr) <= 48 && !strings.Contains(rawAddr, "\n") {
									addr = rawAddr
								}
							}
						}
						si, exists := surfaceMap[sname]
						if !exists {
							surfaceMap[sname] = &SurfaceInfo{
								Name: sname,
								Addr: addr,
								File: pf.rel,
								Line: pos.Line,
							}
						} else if si.Addr == "" && addr != "" {
							si.Addr = addr
						}
					}
				}
			case "Provide", "ProvideValue":
				tStr := ""
				if len(typeArgs) > 0 {
					tStr = exprString(fset, typeArgs[0])
				} else if len(call.Args) >= 2 {
					tStr = inferFuncReturnType(fset, call.Args[1])
				}
				if tStr != "" && !isGenericTypeParam(tStr) && !provideSeen["P|"+tStr] {
					provideSeen["P|"+tStr] = true
					repo.Provides = append(repo.Provides, BindingInfo{Kind: method, Type: tStr, File: pf.rel, Line: pos.Line})
				}
			case "ProvideContract", "ProvideContractNamed":
				tStr := ""
				if len(typeArgs) > 0 {
					tStr = exprString(fset, typeArgs[0])
				} else if len(call.Args) >= 2 {
					argIdx := 1
					if method == "ProvideContractNamed" && len(call.Args) >= 3 {
						argIdx = 2
					}
					tStr = inferFuncReturnType(fset, call.Args[argIdx])
				}
				name := ""
				if method == "ProvideContractNamed" && len(call.Args) >= 2 {
					name, _ = resolveStringExpr(call.Args[1], pf.pkg, constMap)
				}
				if tStr != "" && !isGenericTypeParam(tStr) && !provideSeen["PC|"+tStr+"|"+name] {
					provideSeen["PC|"+tStr+"|"+name] = true
					repo.Provides = append(repo.Provides, BindingInfo{Kind: "ProvideContract", Type: tStr, Name: name, File: pf.rel, Line: pos.Line})
				}
			case "ProvideNamed", "ProvideValueNamed":
				tStr := ""
				if len(typeArgs) > 0 {
					tStr = exprString(fset, typeArgs[0])
				} else if len(call.Args) >= 3 {
					tStr = inferFuncReturnType(fset, call.Args[2])
				}
				name := ""
				if len(call.Args) >= 2 {
					name, _ = resolveStringExpr(call.Args[1], pf.pkg, constMap)
				}
				if tStr != "" && !isGenericTypeParam(tStr) && !provideSeen["PN|"+tStr+"|"+name] {
					provideSeen["PN|"+tStr+"|"+name] = true
					repo.Provides = append(repo.Provides, BindingInfo{Kind: "ProvideNamed", Type: tStr, Name: name, File: pf.rel, Line: pos.Line})
				}
			case "Resolve", "MustResolve", "ResolveNamed", "MustResolveNamed":
				if len(typeArgs) > 0 {
					tStr := exprString(fset, typeArgs[0])
					if isGenericTypeParam(tStr) {
						break
					}
					name := ""
					if strings.Contains(method, "Named") && len(call.Args) >= 2 {
						name, _ = resolveStringExpr(call.Args[1], pf.pkg, constMap)
					}
					key := "R|" + tStr + "|" + name
					if !consumeSeen[key] {
						consumeSeen[key] = true
						repo.Consumes = append(repo.Consumes, BindingInfo{Kind: "Resolve", Type: tStr, Name: name, File: pf.rel, Line: pos.Line})
					}
				}
			}
		}

		surfaceName := ""
		isSurfaceCall := false
		if innerCall, ok := sel.X.(*ast.CallExpr); ok {
			if innerSel, ok := innerCall.Fun.(*ast.SelectorExpr); ok && innerSel.Sel.Name == "Surface" && len(innerCall.Args) >= 1 {
				isSurfaceCall = true
				if v, ok := resolveStringExpr(innerCall.Args[0], pf.pkg, constMap); ok {
					surfaceName = v
				} else {
					raw := strings.TrimSpace(exprString(fset, innerCall.Args[0]))
					if len(raw) <= 48 && !strings.Contains(raw, "\n") {
						surfaceName = raw
					}
				}
			}
		} else if pkgOrRecv != "" {
			if sn, ok := surfaceVars[pkgOrRecv]; ok {
				isSurfaceCall = true
				surfaceName = sn
			} else if surfaceParams[pkgOrRecv] {
				isSurfaceCall = true
			}
		}

		site := physicalSite(fset.PositionFor(sel.Sel.Pos(), false))
		if pf.sites[site] || isModuleFile || pkgOrRecv == "reg" || pkgOrRecv == "r" || isSurfaceCall {
			switch method {
			case "Migrations":
				repo.Features.HasMigrations = true
			case "Worker":
				repo.Features.HasWorker = true
				if len(call.Args) >= 1 {
					if wname, ok := resolveStringExpr(call.Args[0], pf.pkg, constMap); ok && !workerSeen[wname] {
						workerSeen[wname] = true
						repo.Workers = append(repo.Workers, wname)
					}
				}
			case "Health":
				if len(call.Args) >= 1 {
					if hname, ok := resolveStringExpr(call.Args[0], pf.pkg, constMap); ok && !healthSeen[hname] {
						healthSeen[hname] = true
						repo.HealthChecks = append(repo.HealthChecks, hname)
					}
				}
			case "Consumer":
				if len(call.Args) >= 1 {
					if topic, ok := resolveStringExpr(call.Args[0], pf.pkg, constMap); ok && strings.Contains(topic, ".") {
						subTopicSet[topic] = true
					}
				}
			case "MountUserProtocol", "MountPublic", "MountInternalService", "MountInternal", "MountPermission", "MountAuth", "Mount", "MountAuthenticated", "MountAuthScheme":
				args := call.Args
				if method == "MountUserProtocol" {
					if len(args) != 4 {
						break
					}
					args = args[1:]
				}
				if len(args) >= 1 {
					rawPat, ok := resolveStringExpr(args[0], pf.pkg, constMap)
					if !ok {
						break
					}
					httpMethod, cleanPat := splitHTTPPattern(rawPat)
					if !strings.HasPrefix(cleanPat, "/") {
						break
					}
					delete(pf.sites, site)
					sec := "mount"
					perm := ""
					permRaw := ""
					authScheme := ""
					authPolicy := ""
					authSchemeRaw := ""
					authPolicyRaw := ""
					handlerExpr := ""
					switch method {
					case "MountPublic":
						sec = "public"
						if len(args) >= 2 {
							handlerExpr = shortHandlerName(fset, args[1])
						}
					case "MountInternalService", "MountInternal":
						sec = "internal-service"
						handlerExpr = "contract.HTTPHandler"
						if len(args) >= 2 {
							if hName := shortHandlerName(fset, args[1]); hName != "" && !strings.Contains(hName, "NewHTTPHandler") {
								handlerExpr = hName
							}
						}
					case "MountAuth", "MountAuthenticated":
						sec = "auth"
						if len(args) >= 2 {
							handlerExpr = shortHandlerName(fset, args[1])
						}
					case "MountPermission", "MountUserProtocol":
						sec = "permission"
						if len(args) >= 2 {
							permRaw = exprString(fset, args[1])
							if v, ok := resolveStringExpr(args[1], pf.pkg, constMap); ok {
								perm = v
							} else {
								perm = permRaw
							}
						}
						if len(args) >= 3 {
							handlerExpr = shortHandlerName(fset, args[2])
						}
					case "MountAuthScheme":
						sec = "api-auth"
						if len(args) >= 2 {
							authSchemeRaw = exprString(fset, args[1])
							if v, ok := resolveStringExpr(args[1], pf.pkg, constMap); ok {
								authScheme = v
							}
						}
						if len(args) >= 3 {
							authPolicyRaw = exprString(fset, args[2])
							if v, ok := resolveStringExpr(args[2], pf.pkg, constMap); ok {
								authPolicy = v
							}
						}
						if len(args) >= 4 {
							handlerExpr = shortHandlerName(fset, args[3])
						}
					default:
						if len(args) >= 2 {
							handlerExpr = shortHandlerName(fset, args[1])
						}
					}
					rkey := surfaceName + "|" + sec + "|" + httpMethod + "|" + cleanPat + "|" + perm + "|" + authScheme + "|" + authPolicy + "|" + authSchemeRaw + "|" + authPolicyRaw
					// Keep independent domain registrations visible. A generated
					// mount must never hide a handwritten route in another file.
					if repo.Kind == "domain" {
						rkey += "|" + pf.rel
					}
					if !routeSeen[rkey] {
						routeSeen[rkey] = true
						repo.Routes = append(repo.Routes, RouteInfo{
							Repo:          repo.Name,
							Domain:        inferRouteDomain(repo, pf.rel),
							Category:      repo.Category,
							Surface:       surfaceName,
							Group:         routePrefixGroup(cleanPat),
							Method:        httpMethod,
							Pattern:       cleanPat,
							Handler:       handlerExpr,
							Security:      sec,
							Permission:    perm,
							PermRaw:       permRaw,
							AuthScheme:    authScheme,
							AuthPolicy:    authPolicy,
							AuthSchemeRaw: authSchemeRaw,
							AuthPolicyRaw: authPolicyRaw,
							File:          pf.rel,
							Line:          pos.Line,
						})
					}
				}
			}
		}

		return true
	})
}

// collectSurfaceVars collects local variables bound to reg.Surface("name") and
// function parameters typed as *appkit.SurfaceRegistry so Mount* calls on them are scanned.
func collectSurfaceVars(f *ast.File, pkg string, constMap map[string]string) (map[string]string, map[string]bool) {
	vars := map[string]string{}
	params := map[string]bool{}
	extractSurfaceName := func(expr ast.Expr) (string, bool) {
		call, ok := expr.(*ast.CallExpr)
		if !ok || len(call.Args) < 1 {
			return "", false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Surface" {
			return "", false
		}
		// Avoid matching appkit.Surface(...) option constructors.
		if xid, ok := sel.X.(*ast.Ident); ok && xid.Name == "appkit" {
			return "", false
		}
		if v, ok := resolveStringExpr(call.Args[0], pkg, constMap); ok && v != "" {
			return v, true
		}
		return "", true
	}
	isSurfaceRegistryType := func(expr ast.Expr) bool {
		if star, ok := expr.(*ast.StarExpr); ok {
			expr = star.X
		}
		switch t := expr.(type) {
		case *ast.SelectorExpr:
			return t.Sel.Name == "SurfaceRegistry"
		case *ast.Ident:
			return t.Name == "SurfaceRegistry"
		}
		return false
	}

	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			for i := 0; i < len(node.Lhs) && i < len(node.Rhs); i++ {
				id, ok := node.Lhs[i].(*ast.Ident)
				if !ok || id.Name == "_" {
					continue
				}
				if name, ok := extractSurfaceName(node.Rhs[i]); ok {
					vars[id.Name] = name
				}
			}
		case *ast.ValueSpec:
			for i := 0; i < len(node.Names) && i < len(node.Values); i++ {
				if name, ok := extractSurfaceName(node.Values[i]); ok {
					vars[node.Names[i].Name] = name
				}
			}
		case *ast.FuncType:
			if node.Params != nil {
				for _, field := range node.Params.List {
					if isSurfaceRegistryType(field.Type) {
						for _, nm := range field.Names {
							params[nm.Name] = true
						}
					}
				}
			}
		}
		return true
	})
	return vars, params
}

func shortHandlerName(fset *token.FileSet, expr ast.Expr) string {
	// Unwrap middleware/auth/service-loader wrappers to reveal the underlying handler function
	cur := expr
	for depth := 0; depth < 5; depth++ {
		if fl, ok := cur.(*ast.FuncLit); ok && fl.Body != nil && len(fl.Body.List) == 1 {
			if ret, ok := fl.Body.List[0].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
				cur = ret.Results[0]
				continue
			}
		}
		call, ok := cur.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			break
		}
		fnName := exprString(fset, call.Fun)
		lastPart := fnName
		if dot := strings.LastIndex(lastPart, "."); dot >= 0 {
			lastPart = lastPart[dot+1:]
		}
		switch lastPart {
		case "HandlerFunc", "protect", "protectIdem", "protectIdempotent",
			"protectResourceIdem", "protectResourceIdempotent", "refundChecker",
			"withAuth", "requirePerm", "mountServiceHandler", "guardLegacyCardHTTP",
			"WithBizType", "Idempotent", "ResourceIdempotent", "biz", "idempotent", "resourceIdempotent":
			cur = call.Args[len(call.Args)-1]
			continue
		}
		break
	}
	s := exprString(fset, cur)
	if len(s) > 64 || strings.Contains(s, "\n") {
		if call, ok := cur.(*ast.CallExpr); ok {
			return exprString(fset, call.Fun) + "(…)"
		}
		return "http.HandlerFunc"
	}
	return s
}

func inferRouteDomain(repo *RepoInfo, relFile string) string {
	if repo.Domain != "" {
		return repo.Domain
	}
	parts := strings.Split(filepath.ToSlash(relFile), "/")
	if len(parts) > 3 && parts[0] == "internal" && parts[1] == "bff" {
		return "bff-" + parts[2]
	}
	if len(parts) > 2 && parts[0] == "internal" {
		return parts[1]
	}
	return repo.Name
}

func parseHTTPMethodConst(expr ast.Expr) string {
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

func inferFuncReturnType(fset *token.FileSet, expr ast.Expr) string {
	fl, ok := expr.(*ast.FuncLit)
	if !ok || fl.Type == nil || fl.Type.Results == nil || len(fl.Type.Results.List) == 0 {
		return ""
	}
	return exprString(fset, fl.Type.Results.List[0].Type)
}

func splitHTTPPattern(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	parts := strings.SplitN(raw, " ", 2)
	if len(parts) == 2 {
		m := strings.ToUpper(parts[0])
		switch m {
		case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
			return m, strings.TrimSpace(parts[1])
		}
	}
	return "ANY", raw
}

func parseTargetRoles(repoDir string) []TargetRoleSpec {
	var targets []TargetRoleSpec
	cmdDir := filepath.Join(repoDir, "cmd")
	fset := token.NewFileSet()
	_ = filepath.WalkDir(cmdDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "targets.go" {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil
		}
		cMap := map[string]string{}
		collectStringConsts(f, f.Name.Name, cMap)
		ast.Inspect(f, func(n ast.Node) bool {
			vs, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, name := range vs.Names {
				if name.Name != "targetModuleNames" || i >= len(vs.Values) {
					continue
				}
				cl, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					continue
				}
				for _, elt := range cl.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					roleName, ok := resolveStringExpr(kv.Key, f.Name.Name, cMap)
					if !ok {
						continue
					}
					sliceLit, ok := kv.Value.(*ast.CompositeLit)
					if !ok {
						continue
					}
					var mods []string
					for _, m := range sliceLit.Elts {
						if mv, ok := resolveStringExpr(m, f.Name.Name, cMap); ok {
							mods = append(mods, mv)
						}
					}
					targets = append(targets, TargetRoleSpec{Name: roleName, Modules: mods})
				}
			}
			return true
		})
		return nil
	})
	return targets
}
