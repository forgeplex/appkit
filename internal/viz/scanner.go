package viz

import (
	"fmt"
	"github.com/forgeplex/appkit/internal/manifest"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Groups describe structural roles. A package name never determines business meaning.
var defaultGroups = []GroupMeta{
	{ID: "entry", Label: "Systems", Description: "Composition roots and entry points", Accent: "accent", Order: 1},
	{ID: "domain", Label: "Domains", Description: "Declared domain modules", Accent: "ok", Order: 2},
	{ID: "external", Label: "External domains", Description: "Referenced modules outside the workspace", Accent: "violet", Order: 3},
	{ID: "contract", Label: "Contracts", Description: "Service contracts", Accent: "info", Order: 4},
	{ID: "event", Label: "Events", Description: "Published and consumed topics", Accent: "warn", Order: 5},
	{ID: "infra", Label: "Infrastructure", Description: "Adapters and supporting components", Accent: "accent", Order: 6},
}

func ScanWorkspace(root string) (*WorkspaceSnapshot, error) {
	start := time.Now()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}

	snap := &WorkspaceSnapshot{
		RootPath:     absRoot,
		ScannedAt:    start.UTC(),
		AppKitCLIVer: detectAppKitCLIVersion(),
		Groups:       defaultGroups,
	}

	// 1. Discover shared event constants first.
	sharedEventMap := map[string]EventTopicSpec{}
	sharedConstLookup := map[string]string{}
	discoverSharedEvents(absRoot, sharedEventMap, sharedConstLookup)

	// 2. Discover repos with .appkit.yml and contract.yaml files.
	repoDirs := discoverAppKitRepos(absRoot)
	localModuleSet := map[string]string{}

	type rawRepo struct {
		dir string
		cfg *manifest.Project
	}
	var rawRepos []rawRepo
	for _, dir := range repoDirs {
		data, err := os.ReadFile(filepath.Join(dir, ".appkit.yml"))
		if err != nil {
			return nil, err
		}
		cfg, err := manifest.ParseV2(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
		name := filepath.Base(dir)
		if cfg.Module != "" {
			localModuleSet[cfg.Module] = name
		}
		rawRepos = append(rawRepos, rawRepo{dir: dir, cfg: cfg})
	}

	externalMap := map[string]*ExternalDomain{}
	contractMap := map[string]*ContractSpec{}

	// 3. Discover contract.yaml across workspace + shared domain contracts in GOMODCACHE.
	discoverContracts(absRoot, contractMap)
	goModCache := detectGoModCache()
	allContracts := map[string]*ContractSpec{}
	for k, v := range contractMap {
		allContracts[k] = v
	}

	// 4. Analyze each repo.
	for _, rr := range rawRepos {
		repo := analyzeRepo(absRoot, rr.dir, rr.cfg, localModuleSet, sharedConstLookup, externalMap)
		if repo.Kind == "system" {
			discoverExternalContracts(absRoot, goModCache, repo.ForgeplexDeps, allContracts)
		}
		enrichRepoRouteSpecs(rr.dir, &repo, allContracts)
		snap.Repos = append(snap.Repos, repo)
		if repo.Kind == "system" {
			targets := parseTargetRoles(rr.dir)
			snap.Targets = append(snap.Targets, targets...)
			subs := scanSystemSubsystems(rr.dir, repo.Name, rr.cfg)
			snap.Subsystems = append(snap.Subsystems, subs...)
		}
	}

	// Sort repos: system first, then by category order, then name.
	catOrder := map[string]int{}
	for _, g := range defaultGroups {
		catOrder[g.ID] = g.Order
	}
	sort.Slice(snap.Repos, func(i, j int) bool {
		if snap.Repos[i].Kind != snap.Repos[j].Kind {
			return snap.Repos[i].Kind == "system"
		}
		if catOrder[snap.Repos[i].Category] != catOrder[snap.Repos[j].Category] {
			return catOrder[snap.Repos[i].Category] < catOrder[snap.Repos[j].Category]
		}
		return snap.Repos[i].Name < snap.Repos[j].Name
	})

	// Sort external domains by category then name, and scan their SQL schemas from GOMODCACHE or sibling ../domains/.
	for _, ext := range externalMap {
		ext.Category = "external"
		scanExternalDomainSchema(absRoot, goModCache, ext)
		snap.ExternalDomains = append(snap.ExternalDomains, *ext)
	}
	sort.Slice(snap.ExternalDomains, func(i, j int) bool {
		if catOrder[snap.ExternalDomains[i].Category] != catOrder[snap.ExternalDomains[j].Category] {
			return catOrder[snap.ExternalDomains[i].Category] < catOrder[snap.ExternalDomains[j].Category]
		}
		return snap.ExternalDomains[i].Name < snap.ExternalDomains[j].Name
	})

	// 5. Link contracts <-> providers/consumers & aggregate clean edges.
	pkgToDomain := map[string]string{}
	domainToRepo := map[string]string{}
	for _, r := range snap.Repos {
		if r.Domain != "" {
			domainToRepo[r.Domain] = r.Name
		}
		for _, p := range r.Provides {
			if p.Kind == "ProvideContract" {
				if pkg := extractContractPkg(p.Type); pkg != "" {
					pkgToDomain[pkg] = r.Name
					if c, ok := contractMap[pkg]; ok {
						c.Provider = r.Name
					}
				}
			}
		}
	}
	for _, c := range contractMap {
		if c.Provider == "" && c.System != "" {
			if rn, ok := domainToRepo[c.System]; ok {
				c.Provider = rn
				pkgToDomain[c.Package] = rn
			}
		}
		c.Category = "contract"
	}

	// Aggregate edges by (kind, from, to) to avoid parallel spaghetti lines
	type edgeKey struct {
		kind, from, to string
	}
	edgeAgg := map[edgeKey]*TopologyEdge{}
	addAggEdge := func(kind, from, to, detail string, optional bool) {
		if from == "" || to == "" || from == to {
			return
		}
		k := edgeKey{kind: kind, from: from, to: to}
		existing, ok := edgeAgg[k]
		if !ok {
			existing = &TopologyEdge{
				ID:       kind + "|" + from + "|" + to,
				From:     from,
				To:       to,
				Kind:     kind,
				Label:    detail,
				Optional: optional,
			}
			if detail != "" {
				existing.Details = []string{detail}
			}
			edgeAgg[k] = existing
			return
		}
		if !optional {
			existing.Optional = false
		}
		if detail != "" && !slices.Contains(existing.Details, detail) {
			existing.Details = append(existing.Details, detail)
		}
	}

	for _, r := range snap.Repos {
		if r.Kind == "system" {
			for _, dep := range r.ForgeplexDeps {
				switch dep.Kind {
				case "domain-local":
					if targetRepo, ok := localModuleSet[dep.Module]; ok {
						addAggEdge("compose", r.Name, targetRepo, dep.Version, false)
					}
				case "domain-external":
					extName := externalDomainName(dep.Module)
					addAggEdge("compose", r.Name, "ext:"+extName, dep.Version, false)
				}
			}
		}

		for _, c := range r.Consumes {
			pkg := extractContractPkg(c.Type)
			if pkg == "" {
				continue
			}
			if spec, ok := contractMap[pkg]; ok {
				if !slices.Contains(spec.Consumers, r.Name) {
					spec.Consumers = append(spec.Consumers, r.Name)
				}
			}
			if provider, ok := pkgToDomain[pkg]; ok {
				addAggEdge("contract", r.Name, provider, pkg, c.Optional)
			} else if extName := guessExternalFromPkg(pkg, externalMap); extName != "" {
				addAggEdge("contract", r.Name, "ext:"+extName, pkg, c.Optional)
			}
		}

		for _, topic := range r.PublishedTopics {
			et := sharedEventMap[topic]
			et.Topic = topic
			if !slices.Contains(et.Publishers, r.Name) {
				et.Publishers = append(et.Publishers, r.Name)
			}
			sharedEventMap[topic] = et
		}
		for _, topic := range r.SubscribedTopics {
			et := sharedEventMap[topic]
			et.Topic = topic
			if !slices.Contains(et.Subscribers, r.Name) {
				et.Subscribers = append(et.Subscribers, r.Name)
			}
			sharedEventMap[topic] = et
		}
	}

	// Event edges
	for topic, et := range sharedEventMap {
		sort.Strings(et.Publishers)
		sort.Strings(et.Subscribers)
		prefix := strings.Split(topic, ".")[0]
		et.Category = "event"
		sharedEventMap[topic] = et

		pubs := et.Publishers
		if len(pubs) == 0 {
			if rn, ok := domainToRepo[prefix]; ok {
				pubs = []string{rn}
			} else if _, ok := externalMap[prefix]; ok {
				pubs = []string{"ext:" + prefix}
			}
		}
		for _, pub := range pubs {
			for _, sub := range et.Subscribers {
				addAggEdge("event", pub, sub, topic, false)
			}
		}
	}

	// Finalize aggregated edge labels
	for _, e := range edgeAgg {
		sort.Strings(e.Details)
		if len(e.Details) == 1 {
			e.Label = e.Details[0]
		} else if len(e.Details) > 1 {
			if e.Kind == "event" {
				e.Label = fmt.Sprintf("%d events", len(e.Details))
			} else {
				e.Label = fmt.Sprintf("%s +%d", e.Details[0], len(e.Details)-1)
			}
		}
		snap.Edges = append(snap.Edges, *e)
	}
	sort.Slice(snap.Edges, func(i, j int) bool {
		return snap.Edges[i].ID < snap.Edges[j].ID
	})

	// Sort contracts and events.
	for _, c := range contractMap {
		sort.Strings(c.Consumers)
		snap.Contracts = append(snap.Contracts, *c)
	}
	sort.Slice(snap.Contracts, func(i, j int) bool {
		if catOrder[snap.Contracts[i].Category] != catOrder[snap.Contracts[j].Category] {
			return catOrder[snap.Contracts[i].Category] < catOrder[snap.Contracts[j].Category]
		}
		return snap.Contracts[i].Package < snap.Contracts[j].Package
	})

	for _, et := range sharedEventMap {
		snap.SharedEvents = append(snap.SharedEvents, et)
	}
	sort.Slice(snap.SharedEvents, func(i, j int) bool {
		if catOrder[snap.SharedEvents[i].Category] != catOrder[snap.SharedEvents[j].Category] {
			return catOrder[snap.SharedEvents[i].Category] < catOrder[snap.SharedEvents[j].Category]
		}
		return snap.SharedEvents[i].Topic < snap.SharedEvents[j].Topic
	})

	// 6. Permission consistency audit & RLS audit + summary counts.
	boundCountByPerm := map[string]int{}
	localDeclaredPermSet := map[string]bool{}
	allDeclaredPermSet := map[string]bool{}
	for _, r := range snap.Repos {
		for _, rt := range r.Routes {
			if rt.Permission != "" {
				boundCountByPerm[rt.Permission]++
			}
		}
		for _, p := range r.ModulePermissions {
			allDeclaredPermSet[p.Code] = true
		}
		for _, p := range r.Permissions {
			localDeclaredPermSet[p.Code] = true
			allDeclaredPermSet[p.Code] = true
		}
	}
	for _, ext := range snap.ExternalDomains {
		for _, p := range ext.Permissions {
			allDeclaredPermSet[p.Code] = true
		}
	}
	for i := range snap.Repos {
		for j := range snap.Repos[i].Permissions {
			code := snap.Repos[i].Permissions[j].Code
			snap.Repos[i].Permissions[j].BoundRoutes = boundCountByPerm[code]
		}
	}
	for i := range snap.ExternalDomains {
		for j := range snap.ExternalDomains[i].Permissions {
			code := snap.ExternalDomains[i].Permissions[j].Code
			snap.ExternalDomains[i].Permissions[j].BoundRoutes = boundCountByPerm[code]
		}
	}
	var unusedDeclared, undeclaredBound []string
	for code := range localDeclaredPermSet {
		if boundCountByPerm[code] == 0 {
			unusedDeclared = append(unusedDeclared, code)
		}
	}
	for code := range boundCountByPerm {
		if !allDeclaredPermSet[code] {
			undeclaredBound = append(undeclaredBound, code)
		}
	}
	sort.Strings(unusedDeclared)
	sort.Strings(undeclaredBound)
	snap.PermAudit = PermissionAudit{
		TotalDeclared:   len(allDeclaredPermSet),
		TotalBound:      len(boundCountByPerm),
		UnusedDeclared:  unusedDeclared,
		UndeclaredBound: undeclaredBound,
	}

	// AuthScheme & AuthPolicy consistency audit
	declaredSchemeSet := map[string]bool{}
	declaredPolicySet := map[string]bool{}
	boundSchemeCount := map[string]int{}
	boundPolicyCount := map[string]int{}
	totalAuthBoundRoutes := 0
	for _, r := range snap.Repos {
		for _, sc := range r.AuthSchemes {
			declaredSchemeSet[sc.Name] = true
		}
		for _, pol := range r.AuthPolicies {
			declaredPolicySet[pol.Scheme+"/"+pol.Code] = true
		}
		for _, rt := range r.Routes {
			if rt.Security == "api-auth" {
				totalAuthBoundRoutes++
				if rt.AuthScheme != "" {
					boundSchemeCount[rt.AuthScheme]++
				}
				if rt.AuthScheme != "" && rt.AuthPolicy != "" {
					boundPolicyCount[rt.AuthScheme+"/"+rt.AuthPolicy]++
				}
			}
		}
	}
	for i := range snap.Repos {
		for j := range snap.Repos[i].AuthSchemes {
			snap.Repos[i].AuthSchemes[j].BoundRoutes = boundSchemeCount[snap.Repos[i].AuthSchemes[j].Name]
		}
		for j := range snap.Repos[i].AuthPolicies {
			k := snap.Repos[i].AuthPolicies[j].Scheme + "/" + snap.Repos[i].AuthPolicies[j].Code
			snap.Repos[i].AuthPolicies[j].BoundRoutes = boundPolicyCount[k]
		}
	}
	var undeclaredSchemes, undeclaredPolicies, unusedPolicies []string
	for sc := range boundSchemeCount {
		if !declaredSchemeSet[sc] {
			undeclaredSchemes = append(undeclaredSchemes, sc)
		}
	}
	for pk := range boundPolicyCount {
		if !declaredPolicySet[pk] {
			undeclaredPolicies = append(undeclaredPolicies, pk)
		}
	}
	for pk := range declaredPolicySet {
		if boundPolicyCount[pk] == 0 {
			unusedPolicies = append(unusedPolicies, pk)
		}
	}
	sort.Strings(undeclaredSchemes)
	sort.Strings(undeclaredPolicies)
	sort.Strings(unusedPolicies)
	snap.AuthAudit = AuthSchemeAudit{
		TotalSchemes:       len(declaredSchemeSet),
		TotalPolicies:      len(declaredPolicySet),
		TotalBoundRoutes:   totalAuthBoundRoutes,
		UndeclaredSchemes:  undeclaredSchemes,
		UndeclaredPolicies: undeclaredPolicies,
		UnusedPolicies:     unusedPolicies,
	}

	var sum WorkspaceSummary
	recordTables := func(repoName, domainName string, tables []TableInfo) {
		sum.TableCount += len(tables)
		for _, t := range tables {
			if t.EnableRLS {
				sum.RLSTableCount++
			}
			if t.HasTenantID {
				sum.TenantTableCount++
				if !t.EnableRLS || !t.ForceRLS {
					sev := "warn"
					if !t.EnableRLS {
						sev = "error"
					}
					snap.RLSAudit = append(snap.RLSAudit, RLSAuditIssue{
						Schema:    t.Schema,
						Repo:      repoName,
						Domain:    domainName,
						Table:     t.Name,
						File:      t.Source,
						EnableRLS: t.EnableRLS,
						ForceRLS:  t.ForceRLS,
						Severity:  sev,
					})
				}
			}
		}
	}
	for _, r := range snap.Repos {
		if r.Kind == "system" {
			sum.SystemCount++
		} else {
			sum.DomainCount++
		}
		sum.RouteCount += len(r.Routes)
		sum.SurfaceCount += len(r.Surfaces)
		recordTables(r.Name, r.Domain, r.Tables)
	}
	sum.PermissionCount = len(allDeclaredPermSet)
	for _, ext := range snap.ExternalDomains {
		recordTables("ext:"+ext.Name, ext.Name, ext.Tables)
	}
	sum.SubsystemCount = len(snap.Subsystems)
	sum.ExternalDomainCount = len(snap.ExternalDomains)
	sum.ContractCount = len(snap.Contracts)
	for _, c := range snap.Contracts {
		sum.MethodCount += len(c.Methods)
	}
	sum.EventTopicCount = len(snap.SharedEvents)
	sum.TargetCount = len(snap.Targets)
	sum.RLSGapCount = len(snap.RLSAudit)
	snap.RouteDocLint = buildRouteDocLintReport(snap.Repos)
	snap.UnifiedLint = BuildUnifiedLintReport(snap, LintOptions{
		IncludeInfo:     true,
		IncludeExternal: true,
	})
	snap.Summary = sum
	snap.ScanDurationMs = time.Since(start).Milliseconds()

	return snap, nil
}

func detectAppKitCLIVersion() string {
	out, err := exec.Command(appkitBin(), "version").CombinedOutput()
	if err != nil {
		return "not installed"
	}
	return strings.TrimSpace(string(out))
}

func detectGoModCache() string {
	out, err := exec.Command("go", "env", "GOMODCACHE").CombinedOutput()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func scanExternalDomainSchema(workspaceRoot, goModCache string, ext *ExternalDomain) {
	var dir string
	if goModCache != "" && ext.Module != "" && ext.Version != "" {
		cand := filepath.Join(goModCache, filepath.FromSlash(ext.Module)+"@"+ext.Version)
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			dir = cand
			ext.SchemaSource = "gomodcache@" + ext.Version
		}
	}
	if dir == "" {
		// Fallback to sibling ../domains/domain-<name>
		cand := filepath.Join(filepath.Dir(workspaceRoot), "domains", "domain-"+ext.Name)
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			dir = cand
			ext.SchemaSource = "../domains/domain-" + ext.Name
		}
	}
	if dir == "" {
		return
	}
	if info, err := os.Stat(filepath.Join(dir, "db")); err == nil && info.IsDir() {
		ext.Migrations, ext.Tables, ext.QueryFiles = scanSchemaDir(dir, ext.Name)
	}
	ext.Permissions = scanExternalDomainPermissions(dir, ext.Name)
}

func scanExternalDomainPermissions(dir, domainName string) []PermissionInfo {
	fset := token.NewFileSet()
	constMap := map[string]string{}
	var parsed []*parsedGoFile
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "testdata" || name == "sqlc" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		// Only parse files likely to declare permissions/constants to keep scanning fast
		lower := strings.ToLower(d.Name())
		if !strings.Contains(lower, "perm") && !strings.Contains(lower, "module") && !strings.Contains(lower, "catalog") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		pf := &parsedGoFile{rel: filepath.ToSlash(rel), pkg: f.Name.Name, file: f}
		parsed = append(parsed, pf)
		collectStringConsts(f, f.Name.Name, constMap)
		return nil
	})
	dummy := &RepoInfo{Name: "ext:" + domainName, Domain: domainName}
	seen := map[string]bool{}
	for _, pf := range parsed {
		extractPermissions(pf, dummy, constMap, seen)
	}
	return dummy.Permissions
}

func discoverExternalContracts(workspaceRoot, goModCache string, deps []ModuleDep, out map[string]*ContractSpec) {
	scanDir := func(dir string) {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() != "contract.yaml" {
				return nil
			}
			spec := parseContractYAML(path, path)
			if spec.Package != "" {
				if _, exists := out[spec.Package]; !exists {
					out[spec.Package] = &spec
				}
			}
			return nil
		})
	}

	for _, dep := range deps {
		if dep.Kind != "contract" && dep.Kind != "domain-external" {
			continue
		}
		if goModCache != "" && dep.Module != "" && dep.Version != "" {
			cand := filepath.Join(goModCache, filepath.FromSlash(dep.Module)+"@"+dep.Version)
			scanDir(cand)
			if dep.Kind == "domain-external" {
				scanDir(filepath.Join(cand, "contract"))
			}
		}
		if strings.HasPrefix(dep.Module, "github.com/forgeplex/domain-") {
			name := externalDomainName(dep.Module)
			scanDir(filepath.Join(filepath.Dir(workspaceRoot), "domains", "domain-"+name, "contract"))
		}
	}
}

func discoverAppKitRepos(root string) []string {
	var dirs []string
	if _, err := os.Stat(filepath.Join(root, ".appkit.yml")); err == nil {
		dirs = append(dirs, root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return dirs
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" || e.Name() == "appkit-viz" {
			continue
		}
		p := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(p, ".appkit.yml")); err == nil {
			dirs = append(dirs, p)
		}
	}
	sort.Strings(dirs)
	return dirs
}

func extractContractPkg(typeStr string) string {
	s := strings.TrimLeft(typeStr, "*")
	pkg, _, ok := strings.Cut(s, ".")
	if !ok {
		return ""
	}
	if strings.HasSuffix(pkg, "v1") || strings.HasSuffix(pkg, "v2") {
		return pkg
	}
	return ""
}

func guessExternalFromPkg(pkg string, extMap map[string]*ExternalDomain) string {
	base := strings.TrimSuffix(strings.TrimSuffix(pkg, "v1"), "v2")
	if _, ok := extMap[base]; ok {
		return base
	}
	return ""
}

func isGenericTypeParam(t string) bool {
	return len(t) == 1 && t[0] >= 'A' && t[0] <= 'Z'
}
