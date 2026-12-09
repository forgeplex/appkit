package viz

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
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var defaultGroups = []GroupMeta{
	{ID: "entry", Label: "Entry Gateways & BFFs", Description: "Composition roots, API gateways, BFF portals, and MCP endpoints", Accent: "accent", Order: 1},
	{ID: "payment", Label: "Payment & Acquiring", Description: "Checkout, invoicing intents, card acquiring, transfers, paychannels, tokenization", Accent: "ok", Order: 2},
	{ID: "money", Label: "Money, Ledger & Settlement", Description: "Ledger, settlement, treasury, split, virtual accounts, recon, issuing, spend", Accent: "violet", Order: 3},
	{ID: "risk", Label: "Risk, Compliance & Disputes", Description: "Risk engine, AML screening, chargeback disputes, audit logs", Accent: "err", Order: 4},
	{ID: "ops", Label: "Merchant, Agent & Operations", Description: "Merchant onboarding, agent hierarchy, ops workflows, analytics, reporting", Accent: "warn", Order: 5},
	{ID: "infra", Label: "Platform & Infrastructure", Description: "API auth, system config, custom domains, files, webhooks, notifications, messaging", Accent: "cyan", Order: 6},
}

func classifyDomain(name string) string {
	n := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(name, "psp-"), "domain-"))
	switch n {
	case "psp", "gateway", "bff", "collectiongw", "payoutgw", "gatewayauth", "mcpserver", "bff-admin", "bff-merchant", "bff-agent", "bff-personal":
		return "entry"
	case "checkout", "invoice", "cardacquiring", "transfer", "paychannel", "tokenization", "proof":
		return "payment"
	case "ledger", "settlement", "treasury", "split", "virtualaccount", "recon", "invoicing", "issuing", "spend", "subscription", "settlementactor", "holdactor", "ledgerqueue", "payoutreconcile":
		return "money"
	case "risk", "aml", "dispute", "auditlog":
		return "risk"
	case "merchant", "agent", "ops", "analytics", "report", "alertconsumers":
		return "ops"
	case "apiauth", "systemconfig", "customdomain", "files", "webhook", "notification", "email", "telegram", "ssosync", "rolecatalog", "adapters", "kms", "pqc":
		return "infra"
	default:
		if strings.Contains(n, "pay") || strings.Contains(n, "card") || strings.Contains(n, "checkout") {
			return "payment"
		}
		if strings.Contains(n, "ledger") || strings.Contains(n, "settle") || strings.Contains(n, "fund") || strings.Contains(n, "bill") {
			return "money"
		}
		if strings.Contains(n, "risk") || strings.Contains(n, "aml") || strings.Contains(n, "dispute") || strings.Contains(n, "audit") {
			return "risk"
		}
		if strings.Contains(n, "merch") || strings.Contains(n, "agent") || strings.Contains(n, "ops") || strings.Contains(n, "report") || strings.Contains(n, "analytic") {
			return "ops"
		}
		return "infra"
	}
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

	// 1. Discover shared event constants first (e.g. psp-contracts/go/eventsv1).
	sharedEventMap := map[string]EventTopicSpec{}
	sharedConstLookup := map[string]string{}
	discoverSharedEvents(absRoot, sharedEventMap, sharedConstLookup)

	// 2. Discover repos with .appkit.yml and contract.yaml files.
	repoDirs := discoverAppKitRepos(absRoot)
	localModuleSet := map[string]string{}

	type rawRepo struct {
		dir string
		cfg appkitConfig
	}
	var rawRepos []rawRepo
	for _, dir := range repoDirs {
		cfg := parseAppKitYML(filepath.Join(dir, ".appkit.yml"))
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
			subs := scanSystemSubsystems(rr.dir, repo.Name)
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
		ext.Category = classifyDomain(ext.Name)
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
		c.Category = classifyDomain(c.System)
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
		if detail != "" && !slicesContains(existing.Details, detail) {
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
				if !slicesContains(spec.Consumers, r.Name) {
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
			if !slicesContains(et.Publishers, r.Name) {
				et.Publishers = append(et.Publishers, r.Name)
			}
			sharedEventMap[topic] = et
		}
		for _, topic := range r.SubscribedTopics {
			et := sharedEventMap[topic]
			et.Topic = topic
			if !slicesContains(et.Subscribers, r.Name) {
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
		et.Category = classifyDomain(prefix)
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
			if t.EnableRLS || t.ForceRLS {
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
		ext.Migrations, ext.Tables, ext.HasSchemaSnapshot, ext.QueryFiles = scanSchemaDir(dir, ext.Name)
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

type appkitConfig struct {
	Version       int
	Kind          string
	Domain        string
	Module        string
	Contracts     string
	AllowRequires []string
}

func parseAppKitYML(path string) appkitConfig {
	var cfg appkitConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	inAllow := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if inAllow {
			if strings.HasPrefix(line, "- ") {
				val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "- ")), `"'`)
				if val != "" {
					cfg.AllowRequires = append(cfg.AllowRequires, val)
				}
				continue
			}
			inAllow = false
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if idx := strings.Index(v, " #"); idx >= 0 {
			v = strings.TrimSpace(v[:idx])
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "version":
			cfg.Version, _ = strconv.Atoi(v)
		case "kind":
			cfg.Kind = v
		case "domain":
			cfg.Domain = v
		case "module":
			cfg.Module = v
		case "contracts":
			cfg.Contracts = v
		case "allowRequires":
			if v == "" || v == "[]" {
				inAllow = (v == "")
			} else if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
				inner := strings.TrimSpace(v[1 : len(v)-1])
				for _, item := range strings.Split(inner, ",") {
					item = strings.Trim(strings.TrimSpace(item), `"'`)
					if item != "" {
						cfg.AllowRequires = append(cfg.AllowRequires, item)
					}
				}
			}
		}
	}
	return cfg
}

func analyzeRepo(
	root string,
	dir string,
	cfg appkitConfig,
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
	if repo.Kind == "" {
		if repo.Domain == "" {
			repo.Kind = "system"
		} else {
			repo.Kind = "domain"
		}
	}
	if repo.Kind == "system" {
		repo.Category = "entry"
	} else {
		repo.Category = classifyDomain(repo.Domain)
		if repo.Domain == "" {
			repo.Category = classifyDomain(repo.Name)
		}
	}

	parseGoMod(filepath.Join(dir, "go.mod"), &repo, localModuleSet, externalMap)

	constMap := map[string]string{}
	for k, v := range sharedConstLookup {
		constMap[k] = v
	}
	scanRepoGoAST(dir, &repo, constMap)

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
		{name: "http", dir: filepath.Join("internal", "http")},
		{name: "inbox", dir: filepath.Join("internal", "inbox")},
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
				if d.Name() == "sqlc" || d.Name() == "testdata" || d.Name() == "schematool" {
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

func scanSystemSubsystems(repoDir, repoName string) []SubsystemInfo {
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
			Category: classifyDomain(id),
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
					if strings.Contains(p, "psp-contracts/go/") || strings.Contains(p, "/contract/") {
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
			case n == "collectiongw" || n == "payoutgw" || n == "gatewayauth" || n == "mcpserver":
				inspectDir(n, n, "gateway", filepath.Join("internal", n))
			case strings.HasSuffix(n, "actor") || n == "ledgerqueue" || n == "alertconsumers" || n == "payoutreconcile" || n == "proof" || n == "adapters":
				inspectDir(n, n, "orchestrator", filepath.Join("internal", n))
			case n == "rolecatalog" || n == "ssosync" || n == "actionauth" || n == "kms" || n == "runtime":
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
			return list[i].Method < list[j].Method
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

func scanRepoGoAST(repoDir string, repo *RepoInfo, constMap map[string]string) {
	fset := token.NewFileSet()
	var parsedFiles []*parsedGoFile

	internalDir := filepath.Join(repoDir, "internal")
	_ = filepath.WalkDir(internalDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "sqlc" || d.Name() == "testdata" || d.Name() == "schematool" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		repo.TotalGoFiles++
		repo.TotalGoLines += bytes.Count(data, []byte("\n")) + 1

		f, err := parser.ParseFile(fset, path, data, 0)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(repoDir, path)
		pf := &parsedGoFile{rel: rel, pkg: f.Name.Name, file: f}
		parsedFiles = append(parsedFiles, pf)

		collectStringConsts(f, f.Name.Name, constMap)
		return nil
	})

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

		if strings.Contains(pf.rel, "internal/inbox/") || pf.pkg == "inbox" {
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
	rel  string
	pkg  string
	file *ast.File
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
		// Valid AppKit permission codes contain a namespace separator (e.g. "checkout:write")
		if p.Code != "" && strings.Contains(p.Code, ":") && !seen[p.Code] {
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
		if sel, ok := cl.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "PermissionDecl" {
			extractDeclLit(cl)
			return false
		}
		// Case 2: slice []appkit.PermissionDecl{ {Code: ...}, ... }
		if at, ok := cl.Type.(*ast.ArrayType); ok {
			if sel, ok := at.Elt.(*ast.SelectorExpr); ok && sel.Sel.Name == "PermissionDecl" {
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

		if isModuleFile || pkgOrRecv == "reg" || pkgOrRecv == "r" || isSurfaceCall {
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
			case "MountPublic", "MountInternalService", "MountInternal", "MountPermission", "MountAuth", "Mount", "MountAuthenticated", "MountAuthScheme":
				if len(call.Args) >= 1 {
					rawPat, ok := resolveStringExpr(call.Args[0], pf.pkg, constMap)
					if !ok {
						break
					}
					httpMethod, cleanPat := splitHTTPPattern(rawPat)
					if !strings.HasPrefix(cleanPat, "/") {
						break
					}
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
						if len(call.Args) >= 2 {
							handlerExpr = shortHandlerName(fset, call.Args[1])
						}
					case "MountInternalService", "MountInternal":
						sec = "internal-service"
						handlerExpr = "contract.HTTPHandler"
						if len(call.Args) >= 2 {
							if hName := shortHandlerName(fset, call.Args[1]); hName != "" && !strings.Contains(hName, "NewHTTPHandler") {
								handlerExpr = hName
							}
						}
					case "MountAuth", "MountAuthenticated":
						sec = "auth"
						if len(call.Args) >= 2 {
							handlerExpr = shortHandlerName(fset, call.Args[1])
						}
					case "MountPermission":
						sec = "permission"
						if len(call.Args) >= 2 {
							permRaw = exprString(fset, call.Args[1])
							if v, ok := resolveStringExpr(call.Args[1], pf.pkg, constMap); ok {
								perm = v
							} else {
								perm = permRaw
							}
						}
						if len(call.Args) >= 3 {
							handlerExpr = shortHandlerName(fset, call.Args[2])
						}
					case "MountAuthScheme":
						sec = "api-auth"
						if len(call.Args) >= 2 {
							authSchemeRaw = exprString(fset, call.Args[1])
							if v, ok := resolveStringExpr(call.Args[1], pf.pkg, constMap); ok {
								authScheme = v
							}
						}
						if len(call.Args) >= 3 {
							authPolicyRaw = exprString(fset, call.Args[2])
							if v, ok := resolveStringExpr(call.Args[2], pf.pkg, constMap); ok {
								authPolicy = v
							}
						}
						if len(call.Args) >= 4 {
							handlerExpr = shortHandlerName(fset, call.Args[3])
						}
					default:
						if len(call.Args) >= 2 {
							handlerExpr = shortHandlerName(fset, call.Args[1])
						}
					}
					rkey := surfaceName + "|" + sec + "|" + httpMethod + "|" + cleanPat + "|" + perm + "|" + authScheme + "|" + authPolicy + "|" + authSchemeRaw + "|" + authPolicyRaw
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
	f := filepath.ToSlash(relFile)
	switch {
	case strings.Contains(f, "internal/bff/admin/"):
		return "bff-admin"
	case strings.Contains(f, "internal/bff/merchant/"):
		return "bff-merchant"
	case strings.Contains(f, "internal/bff/agent/"):
		return "bff-agent"
	case strings.Contains(f, "internal/bff/personal/"):
		return "bff-personal"
	case strings.Contains(f, "internal/collectiongw/") || strings.Contains(f, "internal/gatewayauth/") || strings.Contains(f, "internal/gwcommon/") || strings.Contains(f, "internal/payoutgw/"):
		return "gateway"
	case strings.Contains(f, "internal/proof/"):
		return "proof"
	default:
		return repo.Name
	}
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

func discoverSharedEvents(root string, eventMap map[string]EventTopicSpec, constLookup map[string]string) {
	fset := token.NewFileSet()
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := d.Name()
			if strings.HasPrefix(n, ".") || n == "node_modules" || n == "vendor" || n == "appkit-viz" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		if !strings.Contains(path, "eventsv1") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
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
					if i >= len(vs.Values) || !strings.HasPrefix(name.Name, "Topic") {
						continue
					}
					if bl, ok := vs.Values[i].(*ast.BasicLit); ok && bl.Kind == token.STRING {
						if unq, err := strconv.Unquote(bl.Value); err == nil {
							constLookup[f.Name.Name+"."+name.Name] = unq
							if !strings.HasSuffix(unq, ".") {
								eventMap[unq] = EventTopicSpec{
									Topic:      unq,
									ConstName:  f.Name.Name + "." + name.Name,
									SourceFile: rel,
								}
							}
						}
					}
				}
			}
		}
		return nil
	})
}

func discoverContracts(root string, out map[string]*ContractSpec) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := d.Name()
			if strings.HasPrefix(n, ".") || n == "node_modules" || n == "vendor" || n == "appkit-viz" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "contract.yaml" {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		spec := parseContractYAML(path, rel)
		if spec.Package != "" {
			out[spec.Package] = &spec
		}
		return nil
	})
}

var inlineFieldRe = regexp.MustCompile(`^\-\s*\{\s*(.+?)\s*\}$`)

func parseContractYAML(path, rel string) ContractSpec {
	spec := ContractSpec{RelPath: rel}
	data, err := os.ReadFile(path)
	if err != nil {
		return spec
	}
	section := ""
	subSection := ""
	var curType *ContractType
	var curMethod *ContractMethod

	flushType := func() {
		if curType != nil {
			spec.Types = append(spec.Types, *curType)
			curType = nil
		}
	}
	flushMethod := func() {
		if curMethod != nil {
			spec.Methods = append(spec.Methods, *curMethod)
			curMethod = nil
		}
	}

	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		rawLine := scanner.Text()
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(rawLine) - len(strings.TrimLeft(rawLine, " "))

		if indent == 0 {
			flushType()
			flushMethod()
			subSection = ""
			k, v, ok := strings.Cut(trimmed, ":")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			switch k {
			case "package":
				spec.Package = v
				spec.ID = v
			case "system":
				spec.System = v
			case "types":
				section = "types"
			case "methods":
				section = "methods"
			default:
				section = ""
			}
			continue
		}

		if section == "types" {
			if indent == 2 && strings.HasPrefix(trimmed, "- name:") {
				flushType()
				subSection = ""
				val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "- name:")), `"'`)
				curType = &ContractType{Name: val}
			} else if curType != nil {
				if indent == 4 {
					k, v, _ := strings.Cut(trimmed, ":")
					k = strings.TrimSpace(k)
					v = strings.Trim(strings.TrimSpace(v), `"'`)
					switch k {
					case "doc":
						curType.Doc = v
					case "fields":
						subSection = "fields"
					}
				} else if indent >= 6 && subSection == "fields" {
					if f, ok := parseInlineField(trimmed); ok {
						curType.Fields = append(curType.Fields, f)
					}
				}
			}
		} else if section == "methods" {
			if indent == 2 && strings.HasPrefix(trimmed, "- name:") {
				flushMethod()
				subSection = ""
				val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "- name:")), `"'`)
				curMethod = &ContractMethod{Name: val}
			} else if curMethod != nil {
				if indent == 4 {
					k, v, _ := strings.Cut(trimmed, ":")
					k = strings.TrimSpace(k)
					v = strings.Trim(strings.TrimSpace(v), `"'`)
					switch k {
					case "path":
						curMethod.Path = v
					case "doc":
						curMethod.Doc = v
					case "idempotent":
						curMethod.Idempotent = (v == "true")
					case "request":
						subSection = "request"
					case "response":
						subSection = "response"
					}
				} else if indent >= 6 && (subSection == "request" || subSection == "response") {
					if f, ok := parseInlineField(trimmed); ok {
						if subSection == "request" {
							curMethod.Request = append(curMethod.Request, f)
						} else {
							curMethod.Response = append(curMethod.Response, f)
						}
					}
				}
			}
		}
	}
	flushType()
	flushMethod()
	return spec
}

func parseInlineField(line string) (ContractField, bool) {
	m := inlineFieldRe.FindStringSubmatch(line)
	if len(m) < 2 {
		return ContractField{}, false
	}
	var f ContractField
	for _, p := range strings.Split(m[1], ",") {
		k, v, ok := strings.Cut(p, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "name":
			f.Name = v
		case "type":
			f.Type = v
		case "required":
			f.Required = (v == "true")
		}
	}
	return f, f.Name != ""
}

func scanRepoSchema(repoDir string, repo *RepoInfo) {
	migs, tables, hasSnap, qfiles := scanSchemaDir(repoDir, repo.Domain)
	repo.Migrations = migs
	repo.Tables = tables
	repo.HasSchemaSnapshot = hasSnap
	if len(repo.QueryFiles) == 0 {
		repo.QueryFiles = qfiles
	}
}

func scanSchemaDir(repoDir, defaultSchema string) ([]MigrationFile, []TableInfo, bool, []string) {
	var migrations []MigrationFile
	var queryFiles []string

	if entries, err := os.ReadDir(filepath.Join(repoDir, "db", "queries")); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
				queryFiles = append(queryFiles, e.Name())
			}
		}
		sort.Strings(queryFiles)
	}

	migDir := filepath.Join(repoDir, "db", "migrations")
	var migSQL strings.Builder
	if entries, err := os.ReadDir(migDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			info, _ := e.Info()
			var sz int64
			if info != nil {
				sz = info.Size()
			}
			seq := strings.Split(e.Name(), "_")[0]
			migrations = append(migrations, MigrationFile{
				Name: e.Name(),
				Seq:  seq,
				Size: sz,
			})
		}
		sort.Slice(migrations, func(i, j int) bool {
			return migrations[i].Name < migrations[j].Name
		})
		for _, m := range migrations {
			if b, err := os.ReadFile(filepath.Join(migDir, m.Name)); err == nil {
				migSQL.Write(b)
				migSQL.WriteString("\n;\n")
			}
		}
	}

	schemaPath := filepath.Join(repoDir, "db", "schema.sql")
	if data, err := os.ReadFile(schemaPath); err == nil {
		snapTables := parseSQLTables(string(data), defaultSchema, "db/schema.sql")
		if migSQL.Len() > 0 {
			migTables := parseSQLTables(migSQL.String(), defaultSchema, "db/migrations")
			return migrations, mergeTableLists(snapTables, migTables), true, queryFiles
		}
		return migrations, snapTables, true, queryFiles
	}

	if migSQL.Len() > 0 {
		return migrations, parseSQLTables(migSQL.String(), defaultSchema, "db/migrations"), false, queryFiles
	}
	return migrations, nil, false, queryFiles
}

// mergeTableLists prefers schema.sql definitions while filling in any newer migration tables or partition counts.
func mergeTableLists(primary, secondary []TableInfo) []TableInfo {
	byName := map[string]*TableInfo{}
	var order []string
	for _, t := range primary {
		cp := t
		byName[t.Name] = &cp
		order = append(order, t.Name)
	}
	for _, t := range secondary {
		if existing, ok := byName[t.Name]; ok {
			if existing.PartitionBy == "" && t.PartitionBy != "" {
				existing.PartitionBy = t.PartitionBy
			}
			if t.PartitionCount > existing.PartitionCount {
				existing.PartitionCount = t.PartitionCount
			}
			if t.IndexCount > existing.IndexCount {
				existing.IndexCount = t.IndexCount
			}
			if t.EnableRLS {
				existing.EnableRLS = true
			}
			if t.ForceRLS {
				existing.ForceRLS = true
			}
			// Merge any columns added in migrations after schema snapshot
			colSet := map[string]bool{}
			for _, c := range existing.Columns {
				colSet[c.Name] = true
			}
			for _, c := range t.Columns {
				if !colSet[c.Name] {
					existing.Columns = append(existing.Columns, c)
					if c.Name == "tenant_id" {
						existing.HasTenantID = true
					}
				}
			}
		} else {
			cp := t
			byName[t.Name] = &cp
			order = append(order, t.Name)
		}
	}
	sort.Strings(order)
	out := make([]TableInfo, 0, len(order))
	for _, name := range order {
		out = append(out, *byName[name])
	}
	return out
}

var (
	createTableHeadRe = regexp.MustCompile(`(?is)^CREATE\s+(?:UNLOGGED\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"?([a-zA-Z0-9_]+)"?\.)?"?([a-zA-Z0-9_]+)"?\s*`)
	partitionOfRe     = regexp.MustCompile(`(?is)^PARTITION\s+OF\s+(?:"?([a-zA-Z0-9_]+)"?\.)?"?([a-zA-Z0-9_]+)"?`)
	partitionByRe     = regexp.MustCompile(`(?is)PARTITION\s+BY\s+(RANGE|LIST|HASH)\s*\(([^)]+)\)`)
	enableRLSRe       = regexp.MustCompile(`(?is)ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?(?:"?([a-zA-Z0-9_]+)"?\.)?"?([a-zA-Z0-9_]+)"?\s+ENABLE\s+ROW\s+LEVEL\s+SECURITY`)
	forceRLSRe        = regexp.MustCompile(`(?is)ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?(?:"?([a-zA-Z0-9_]+)"?\.)?"?([a-zA-Z0-9_]+)"?\s+FORCE\s+ROW\s+LEVEL\s+SECURITY`)
	alterAddColRe     = regexp.MustCompile(`(?is)ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?(?:"?([a-zA-Z0-9_]+)"?\.)?"?([a-zA-Z0-9_]+)"?\s+ADD\s+(?:COLUMN\s+)?(?:IF\s+NOT\s+EXISTS\s+)?"?([a-zA-Z0-9_]+)"?\s+(.+)$`)
	createIndexRe     = regexp.MustCompile(`(?is)^CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?\S+\s+ON\s+(?:ONLY\s+)?(?:"?([a-zA-Z0-9_]+)"?\.)?"?([a-zA-Z0-9_]+)"?`)
	fkInlineRe        = regexp.MustCompile(`(?i)REFERENCES\s+(?:"?[a-zA-Z0-9_]+"?\.)?"?([a-zA-Z0-9_]+)"?(?:\s*\("?([a-zA-Z0-9_]+)"?\))?`)
	alterFKRe         = regexp.MustCompile(`(?is)ALTER\s+TABLE\s+(?:ONLY\s+)?(?:"?[a-zA-Z0-9_]+"?\.)?"?([a-zA-Z0-9_]+)"?\s+ADD\s+CONSTRAINT\s+\S+\s+FOREIGN\s+KEY\s*\("?([a-zA-Z0-9_]+)"?\)\s+REFERENCES\s+(?:"?[a-zA-Z0-9_]+"?\.)?"?([a-zA-Z0-9_]+)"?\s*\("?([a-zA-Z0-9_]+)"?\)`)
)

// splitSQLStatements splits PostgreSQL scripts into top-level statements while respecting
// single-quoted strings, dollar-quoted blocks ($tag$...$tag$), and -- / /* */ comments.
func splitSQLStatements(src string) []string {
	var stmts []string
	var cur strings.Builder
	n := len(src)
	i := 0
	for i < n {
		ch := src[i]
		// Line comment --
		if ch == '-' && i+1 < n && src[i+1] == '-' {
			for i < n && src[i] != '\n' {
				i++
			}
			cur.WriteByte('\n')
			continue
		}
		// Block comment /* ... */
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i += 2
			cur.WriteByte(' ')
			continue
		}
		// Single-quoted string literal
		if ch == '\'' {
			cur.WriteByte(ch)
			i++
			for i < n {
				cur.WriteByte(src[i])
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						cur.WriteByte(src[i+1])
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		// Dollar-quoted string ($tag$...$tag$)
		if ch == '$' {
			tagEnd := i + 1
			for tagEnd < n && (src[tagEnd] == '_' || (src[tagEnd] >= 'a' && src[tagEnd] <= 'z') || (src[tagEnd] >= 'A' && src[tagEnd] <= 'Z') || (src[tagEnd] >= '0' && src[tagEnd] <= '9')) {
				tagEnd++
			}
			if tagEnd < n && src[tagEnd] == '$' {
				tag := src[i : tagEnd+1]
				endIdx := strings.Index(src[tagEnd+1:], tag)
				if endIdx >= 0 {
					// Replace function body with placeholder so inner dynamic SQL isn't misparsed
					cur.WriteString("$$...$$")
					i = tagEnd + 1 + endIdx + len(tag)
					continue
				}
			}
		}
		if ch == ';' {
			s := strings.TrimSpace(cur.String())
			if s != "" {
				stmts = append(stmts, s)
			}
			cur.Reset()
			i++
			continue
		}
		cur.WriteByte(ch)
		i++
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		stmts = append(stmts, s)
	}
	return stmts
}

// extractParenBody extracts the balanced (...) body starting at the first '(' in s, returning (body, remainder, ok).
func extractParenBody(s string) (string, string, bool) {
	openIdx := strings.IndexByte(s, '(')
	if openIdx < 0 {
		return "", s, false
	}
	depth := 0
	inSingle := false
	for i := openIdx; i < len(s); i++ {
		c := s[i]
		if inSingle {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[openIdx+1 : i], strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", s, false
}

// splitTopLevelComma splits a CREATE TABLE (...) body on commas at parenthesis depth 0.
func splitTopLevelComma(body string) []string {
	var parts []string
	depth := 0
	inSingle := false
	start := 0
	for i := 0; i < len(body); i++ {
		c := body[i]
		if inSingle {
			if c == '\'' {
				if i+1 < len(body) && body[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				if p := strings.TrimSpace(body[start:i]); p != "" {
					parts = append(parts, p)
				}
				start = i + 1
			}
		}
	}
	if p := strings.TrimSpace(body[start:]); p != "" {
		parts = append(parts, p)
	}
	return parts
}

func parseSQLTables(sqlText, defaultSchema, source string) []TableInfo {
	tableMap := map[string]*TableInfo{}
	var order []string
	partitionCounts := map[string]int{}

	stmts := splitSQLStatements(sqlText)
	for _, stmt := range stmts {
		// 1. CREATE TABLE ...
		if loc := createTableHeadRe.FindStringSubmatchIndex(stmt); loc != nil {
			m := createTableHeadRe.FindStringSubmatch(stmt)
			schema := m[1]
			if schema == "" {
				schema = defaultSchema
			}
			name := m[2]
			rest := strings.TrimSpace(stmt[loc[1]:])

			// Partition child table: CREATE TABLE child PARTITION OF parent ...
			if pm := partitionOfRe.FindStringSubmatch(rest); pm != nil {
				parent := pm[2]
				partitionCounts[parent]++
				continue
			}

			body, tail, ok := extractParenBody(rest)
			if !ok {
				continue
			}
			if _, exists := tableMap[name]; exists {
				continue
			}

			t := &TableInfo{
				Schema: schema,
				Name:   name,
				Source: source,
			}
			if pb := partitionByRe.FindStringSubmatch(tail); pb != nil {
				t.PartitionBy = strings.ToUpper(pb[1]) + " (" + strings.TrimSpace(pb[2]) + ")"
			}

			for _, item := range splitTopLevelComma(body) {
				line := strings.TrimSpace(item)
				if line == "" {
					continue
				}
				upper := strings.ToUpper(line)
				if strings.HasPrefix(upper, "PRIMARY KEY") || strings.HasPrefix(upper, "CONSTRAINT") ||
					strings.HasPrefix(upper, "UNIQUE") || strings.HasPrefix(upper, "CHECK") ||
					strings.HasPrefix(upper, "FOREIGN KEY") || strings.HasPrefix(upper, "EXCLUDE") ||
					strings.HasPrefix(upper, "LIKE ") {
					if fk := fkInlineRe.FindStringSubmatch(line); len(fk) >= 2 {
						t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Column: "fk", RefTable: fk[1], RefColumn: fk[2]})
					}
					continue
				}
				fields := strings.Fields(line)
				if len(fields) < 2 {
					continue
				}
				colName := strings.Trim(fields[0], `"`)
				if !isSQLIdent(colName) {
					continue
				}
				colType := extractColumnType(fields[1:])
				if colType == "" {
					continue
				}
				notNull := strings.Contains(upper, "NOT NULL")
				isPK := strings.Contains(upper, "PRIMARY KEY")
				if colName == "tenant_id" {
					t.HasTenantID = true
				}
				t.Columns = append(t.Columns, ColumnInfo{
					Name:    colName,
					Type:    colType,
					NotNull: notNull,
					IsPK:    isPK,
				})
				if fk := fkInlineRe.FindStringSubmatch(line); len(fk) >= 2 {
					t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Column: colName, RefTable: fk[1], RefColumn: fk[2]})
				}
			}

			tableMap[name] = t
			order = append(order, name)
			continue
		}

		// 2. ENABLE / FORCE ROW LEVEL SECURITY
		if m := enableRLSRe.FindStringSubmatch(stmt); m != nil {
			if t, ok := tableMap[m[2]]; ok {
				t.EnableRLS = true
			}
		}
		if m := forceRLSRe.FindStringSubmatch(stmt); m != nil {
			if t, ok := tableMap[m[2]]; ok {
				t.ForceRLS = true
			}
		}

		// 3. ALTER TABLE ... ADD COLUMN ...
		if m := alterAddColRe.FindStringSubmatch(stmt); m != nil {
			if t, ok := tableMap[m[2]]; ok {
				colName := m[3]
				if isSQLIdent(colName) {
					exists := false
					for _, c := range t.Columns {
						if c.Name == colName {
							exists = true
							break
						}
					}
					if !exists {
						restFields := strings.Fields(m[4])
						colType := extractColumnType(restFields)
						if colType != "" {
							if colName == "tenant_id" {
								t.HasTenantID = true
							}
							t.Columns = append(t.Columns, ColumnInfo{
								Name:    colName,
								Type:    colType,
								NotNull: strings.Contains(strings.ToUpper(m[4]), "NOT NULL"),
							})
						}
					}
				}
			}
		}

		// 4. ALTER TABLE ... ADD CONSTRAINT ... FOREIGN KEY
		if m := alterFKRe.FindStringSubmatch(stmt); m != nil {
			if t, ok := tableMap[m[1]]; ok {
				t.ForeignKeys = append(t.ForeignKeys, ForeignKey{
					Column: m[2], RefTable: m[3], RefColumn: m[4],
				})
			}
		}

		// 5. CREATE INDEX ... ON table
		if m := createIndexRe.FindStringSubmatch(stmt); m != nil {
			if t, ok := tableMap[m[2]]; ok {
				t.IndexCount++
			}
		}
	}

	for parent, cnt := range partitionCounts {
		if t, ok := tableMap[parent]; ok {
			t.PartitionCount = cnt
		}
	}

	sort.Strings(order)
	tables := make([]TableInfo, 0, len(order))
	for _, name := range order {
		tables = append(tables, *tableMap[name])
	}
	return tables
}

func extractColumnType(tokens []string) string {
	var out []string
	for _, tok := range tokens {
		u := strings.ToUpper(tok)
		if u == "NOT" || u == "NULL" || u == "DEFAULT" || u == "CONSTRAINT" ||
			u == "PRIMARY" || u == "UNIQUE" || u == "CHECK" || u == "REFERENCES" || u == "GENERATED" {
			break
		}
		out = append(out, tok)
		if len(out) >= 4 {
			break
		}
	}
	raw := strings.Join(out, " ")
	switch strings.ToLower(raw) {
	case "timestamp with time zone":
		return "timestamptz"
	case "timestamp without time zone":
		return "timestamp"
	case "time with time zone":
		return "timetz"
	case "character varying":
		return "varchar"
	default:
		return raw
	}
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

func slicesContains(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func isGenericTypeParam(t string) bool {
	return len(t) == 1 && t[0] >= 'A' && t[0] <= 'Z'
}

var sqlIdentRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func isSQLIdent(s string) bool {
	if !sqlIdentRe.MatchString(s) {
		return false
	}
	switch strings.ToUpper(s) {
	case "CHECK", "CONSTRAINT", "PRIMARY", "UNIQUE", "FOREIGN", "REFERENCES", "AND", "OR", "NOT", "IN", "CASE", "WHEN", "THEN", "ELSE", "END":
		return false
	}
	return true
}
