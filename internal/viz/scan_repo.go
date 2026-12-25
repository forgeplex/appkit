package viz

import (
	"bufio"
	"bytes"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func analyzeRepo(
	root string,
	dir string,
	cfg *manifest.Project,
	localModuleSet map[string]string,
	sharedConstLookup map[string]string,
	externalMap map[string]*ExternalDomain,
) RepoInfo {
	rel, _ := filepath.Rel(root, dir)
	repo := RepoInfo{
		Name:          filepath.Base(dir),
		RelPath:       rel,
		AbsPath:       dir,
		Kind:          cfg.Kind,
		Domain:        cfg.Domain,
		Module:        cfg.Module,
		ContractsRef:  cfg.Contracts,
		AllowRequires: cfg.AllowRequires,
	}
	if repo.Kind == "system" {
		repo.Category = "entry"
	} else {
		repo.Category = "domain"
		repo.Lifecycles = scanLifecycles(dir, repo.Domain)
	}

	repo.Declarations = &DeclarationReport{Repo: repo.Name}
	if counts, adapters, sites, err := assembly.InspectDeclarations(dir, cfg); err != nil {
		repo.Declarations.Error = err.Error()
	} else {
		repo.Declarations.Counts = &counts
		repo.Declarations.Adapters = adapters
		repo.Declarations.MountCandidates = sites
	}
	parseGoMod(filepath.Join(dir, "go.mod"), &repo, localModuleSet, externalMap)
	repo.ModulePermissions = pinnedPermissions(dir, cfg)

	constMap := map[string]string{}
	for k, v := range sharedConstLookup {
		constMap[k] = v
	}
	scanRepoGoAST(dir, &repo, cfg, constMap)

	// Group routes by resource prefix
	repo.RouteGroups = buildRouteGroups(repo.Routes)

	// Scan internal hexagonal/AppKit layers for domain repos
	if repo.Kind == "domain" {
		repo.Layers = scanDomainLayers(dir, repo.Domain)
	}

	// Scan cmd binaries
	if entries, err := os.ReadDir(filepath.Join(dir, "cmd")); err == nil {
		for _, e := range entries {
			if e.IsDir() && e.Name() != "internal" {
				if _, err := os.Stat(filepath.Join(dir, "cmd", e.Name(), "main.go")); err == nil {
					repo.CmdBinaries = append(repo.CmdBinaries, e.Name())
				}
			}
		}
		sort.Strings(repo.CmdBinaries)
	}

	// Scan db/queries/*.sql
	if entries, err := os.ReadDir(filepath.Join(dir, "db", "queries")); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
				repo.QueryFiles = append(repo.QueryFiles, e.Name())
			}
		}
		sort.Strings(repo.QueryFiles)
	}

	scanRepoSchema(dir, &repo)
	return repo
}

func scanDomainLayers(repoDir, domain string) []LayerInfo {
	layerDefs := []struct {
		name string
		dir  string
	}{
		{name: "http", dir: filepath.Join("gen", "http")},
		{name: "inbox", dir: filepath.Join("gen", "inbox")},
		{name: "module", dir: filepath.Join("internal", "module")},
		{name: "domain", dir: filepath.Join("internal", domain)},
		{name: "postgres", dir: filepath.Join("internal", "postgres")},
	}

	var layers []LayerInfo
	fset := token.NewFileSet()
	for _, ld := range layerDefs {
		abs := filepath.Join(repoDir, ld.dir)
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			continue
		}
		li := LayerInfo{Name: ld.name, Path: ld.dir}
		symSeen := map[string]bool{}
		_ = filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "sqlc" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			if strings.HasSuffix(d.Name(), "_test.go") {
				li.TestFiles++
				return nil
			}
			li.GoFiles++
			data, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil
			}
			lines := bytes.Count(data, []byte("\n")) + 1
			li.Lines += lines
			if lines > li.MaxFileLine {
				li.MaxFileLine = lines
				li.MaxFile = d.Name()
			}
			if f, perr := parser.ParseFile(fset, path, data, 0); perr == nil {
				for _, decl := range f.Decls {
					if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.TYPE {
						for _, sp := range gd.Specs {
							if ts, ok := sp.(*ast.TypeSpec); ok && ts.Name.IsExported() {
								n := ts.Name.Name
								if isInterestingSymbol(n) && !symSeen[n] && len(li.KeySymbols) < 8 {
									symSeen[n] = true
									li.KeySymbols = append(li.KeySymbols, n)
								}
							}
						}
					}
				}
			}
			return nil
		})
		sort.Strings(li.KeySymbols)
		layers = append(layers, li)
	}
	return layers
}

func isInterestingSymbol(name string) bool {
	for _, suf := range []string{"Service", "Handlers", "Handler", "Store", "Client", "Publisher", "Consumer", "Resolver", "Options", "Router"} {
		if strings.HasSuffix(name, suf) {
			return true
		}
	}
	return false
}

func scanSystemSubsystems(repoDir, repoName string, cfg *manifest.Project) []SubsystemInfo {
	var subs []SubsystemInfo
	fset := token.NewFileSet()

	inspectDir := func(id, name, role, relDir string) {
		abs := filepath.Join(repoDir, relDir)
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return
		}
		sub := SubsystemInfo{
			ID:       "sub:" + id,
			Repo:     repoName,
			Name:     name,
			Role:     role,
			Category: "infra",
			RelPath:  relDir,
		}
		if role == "gateway" || role == "bff" {
			sub.Category = "entry"
		}
		contractSeen := map[string]bool{}
		typeSeen := map[string]bool{}

		_ = filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			if strings.HasSuffix(d.Name(), "_test.go") {
				sub.TestFiles++
				return nil
			}
			sub.GoFiles++
			data, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil
			}
			sub.Lines += bytes.Count(data, []byte("\n")) + 1
			if f, perr := parser.ParseFile(fset, path, data, 0); perr == nil {
				for _, imp := range f.Imports {
					p, _ := strconv.Unquote(imp.Path.Value)
					if cfg.ContractModule(p) != "" {
						base := filepath.Base(p)
						if (strings.HasSuffix(base, "v1") || strings.HasSuffix(base, "v2")) && !contractSeen[base] {
							contractSeen[base] = true
							sub.ContractDeps = append(sub.ContractDeps, base)
						}
					}
				}
				ast.Inspect(f, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok {
						if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
							if strings.HasPrefix(sel.Sel.Name, "Handle") || strings.HasPrefix(sel.Sel.Name, "Mount") {
								sub.RouteCount++
							}
						}
					}
					if ts, ok := n.(*ast.TypeSpec); ok && ts.Name.IsExported() {
						if isInterestingSymbol(ts.Name.Name) && !typeSeen[ts.Name.Name] && len(sub.KeyTypes) < 6 {
							typeSeen[ts.Name.Name] = true
							sub.KeyTypes = append(sub.KeyTypes, ts.Name.Name)
						}
					}
					return true
				})
			}
			return nil
		})
		if sub.GoFiles > 0 {
			sort.Strings(sub.ContractDeps)
			sort.Strings(sub.KeyTypes)
			subs = append(subs, sub)
		}
	}

	// BFF sub-portals (internal/bff/*)
	bffDir := filepath.Join(repoDir, "internal", "bff")
	if entries, err := os.ReadDir(bffDir); err == nil {
		for _, e := range entries {
			if e.IsDir() && e.Name() != "bfftest" && e.Name() != "bffstore" {
				inspectDir("bff-"+e.Name(), "bff-"+e.Name(), "bff", filepath.Join("internal", "bff", e.Name()))
			}
		}
	}

	// Known system internal packages
	internalDir := filepath.Join(repoDir, "internal")
	if entries, err := os.ReadDir(internalDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			n := e.Name()
			switch {
			case n == "bff" || n == "testdata" || strings.HasPrefix(n, "."):
				continue
			case strings.HasSuffix(n, "gw") || strings.Contains(n, "gateway") || strings.HasSuffix(n, "server"):
				inspectDir(n, n, "gateway", filepath.Join("internal", n))
			case strings.HasSuffix(n, "actor") || strings.HasSuffix(n, "queue") || strings.HasSuffix(n, "worker") || strings.HasSuffix(n, "consumers"):
				inspectDir(n, n, "orchestrator", filepath.Join("internal", n))
			default:
				inspectDir(n, n, "infra", filepath.Join("internal", n))
			}
		}
	}

	// cmd/internal/* wiring bridges
	cmdInternal := filepath.Join(repoDir, "cmd", "internal")
	if entries, err := os.ReadDir(cmdInternal); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				inspectDir("wiring-"+e.Name(), e.Name(), "wiring", filepath.Join("cmd", "internal", e.Name()))
			}
		}
	}

	roleOrd := map[string]int{"gateway": 1, "bff": 2, "orchestrator": 3, "wiring": 4, "infra": 5}
	sort.Slice(subs, func(i, j int) bool {
		if roleOrd[subs[i].Role] != roleOrd[subs[j].Role] {
			return roleOrd[subs[i].Role] < roleOrd[subs[j].Role]
		}
		return subs[i].Name < subs[j].Name
	})
	return subs
}

func buildRouteGroups(routes []RouteInfo) []RouteGroup {
	gm := map[string][]RouteInfo{}
	for _, r := range routes {
		g := r.Group
		if g == "" {
			g = routePrefixGroup(r.Pattern)
		}
		gm[g] = append(gm[g], r)
	}
	var groups []RouteGroup
	for prefix, list := range gm {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Pattern != list[j].Pattern {
				return list[i].Pattern < list[j].Pattern
			}
			if list[i].Method != list[j].Method {
				return list[i].Method < list[j].Method
			}
			return list[i].Surface < list[j].Surface
		})
		groups = append(groups, RouteGroup{Prefix: prefix, Count: len(list), Routes: list})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Prefix < groups[j].Prefix })
	return groups
}

func routePrefixGroup(pattern string) string {
	trimmed := strings.TrimPrefix(pattern, "/")
	parts := strings.Split(trimmed, "/")
	// e.g. /checkout/v1/sessions/{id} -> /checkout/v1/sessions
	// e.g. /internal/v1/checkout/ -> /internal/v1/checkout
	// e.g. /checkout/v1/public/sessions/{token} -> /checkout/v1/public
	var kept []string
	for _, p := range parts {
		if p == "" || strings.HasPrefix(p, "{") {
			break
		}
		kept = append(kept, p)
		if len(kept) >= 3 {
			break
		}
	}
	if len(kept) == 0 {
		return "/"
	}
	return "/" + strings.Join(kept, "/")
}

func parseGoMod(path string, repo *RepoInfo, localModuleSet map[string]string, externalMap map[string]*ExternalDomain) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	inRequire := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "go ") {
			repo.GoVersion = strings.TrimSpace(strings.TrimPrefix(line, "go "))
			continue
		}
		if strings.HasPrefix(line, "require (") {
			inRequire = true
			continue
		}
		if inRequire && line == ")" {
			inRequire = false
			continue
		}
		if strings.HasPrefix(line, "require ") && !strings.Contains(line, "(") {
			parseRequireLine(strings.TrimPrefix(line, "require "), repo, localModuleSet, externalMap)
			continue
		}
		if inRequire {
			parseRequireLine(line, repo, localModuleSet, externalMap)
		}
	}
}

func parseRequireLine(line string, repo *RepoInfo, localModuleSet map[string]string, externalMap map[string]*ExternalDomain) {
	if strings.Contains(line, "// indirect") {
		return
	}
	if idx := strings.Index(line, "//"); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return
	}
	mod, ver := fields[0], fields[1]
	if !strings.HasPrefix(mod, "github.com/forgeplex/") {
		return
	}
	if mod == "github.com/forgeplex/appkit" {
		repo.AppKitVersion = ver
		repo.ForgeplexDeps = append(repo.ForgeplexDeps, ModuleDep{Module: mod, Version: ver, Kind: "appkit"})
		return
	}
	kind := "other"
	if _, ok := localModuleSet[mod]; ok {
		kind = "domain-local"
	} else if strings.Contains(mod, "/contract") || strings.Contains(mod, "-contracts") {
		kind = "contract"
		if strings.HasPrefix(mod, "github.com/forgeplex/domain-") {
			name := externalDomainName(mod)
			if ext, ok := externalMap[name]; ok {
				ext.HasContract = true
			}
		}
	} else if strings.HasPrefix(mod, "github.com/forgeplex/domain-") {
		kind = "domain-external"
		name := externalDomainName(mod)
		if _, ok := externalMap[name]; !ok {
			externalMap[name] = &ExternalDomain{
				Name:    name,
				Module:  mod,
				Version: ver,
			}
		}
	} else if strings.HasPrefix(mod, "github.com/forgeplex/bus") {
		kind = "bus"
	}
	repo.ForgeplexDeps = append(repo.ForgeplexDeps, ModuleDep{Module: mod, Version: ver, Kind: kind})
}

func externalDomainName(mod string) string {
	s := strings.TrimPrefix(mod, "github.com/forgeplex/domain-")
	if idx := strings.Index(s, "/"); idx >= 0 {
		s = s[:idx]
	}
	return s
}
