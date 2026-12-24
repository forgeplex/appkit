package assembly

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/mod/modfile"
)

// MigrationInspection compares declarations. It deliberately has no plan,
// approval digest or apply path. Mounted denotes selection by the target,
// never a claim that a server started or a principal was authorized.
type MigrationInspection struct {
	Baseline  MigrationInventory    `json:"baseline"`
	Candidate *MigrationInventory   `json:"candidate,omitempty"`
	Changes   []MigrationDifference `json:"changes"`
}

type MigrationInventory struct {
	Adapters []AdapterBinding `json:"adapters,omitempty"`
	// Only present for a historical HTTP baseline with a separate, unverified
	// contract. This fingerprint is evidence for review, not an approval token.
	ParallelContractSHA256 string            `json:"parallelContractSHA256,omitempty"`
	Kind                   string            `json:"kind"`
	Name                   string            `json:"name"`
	Domain                 string            `json:"domain,omitempty"`
	Module                 string            `json:"module"`
	DomainModule           string            `json:"domainModule,omitempty"`
	Requires               map[string]string `json:"requires,omitempty"`
	Targets                []MigrationTarget `json:"targets"`
	Entries                []MigrationEntry  `json:"entries"`
	Review                 []string          `json:"review"`
}

type MigrationTarget struct {
	Tasks        *[]string          `json:"tasks,omitempty"`
	CommandFlags bool               `json:"commandFlags,omitempty"`
	Assembly     string             `json:"assembly,omitempty"`
	Handlers     []manifest.Handler `json:"handlers,omitempty"`
	Target       string             `json:"target"`
	Mode         string             `json:"mode"`
	Roles        map[string]string  `json:"roles,omitempty"`
	Presets      map[string]string  `json:"presets,omitempty"`
	Ceiling      []string           `json:"ceiling,omitempty"`
	Middleware   []string           `json:"middleware,omitempty"`
	RequestGuard bool               `json:"requestGuard,omitempty"`
}

type MigrationEntry struct {
	Middleware      []string             `json:"middleware,omitempty"`
	Target          string               `json:"target"`
	Operation       string               `json:"operation"`
	Kind            string               `json:"kind"`
	Source          string               `json:"source"`
	Selection       string               `json:"selection"`
	Status          string               `json:"status"`
	Next            string               `json:"next"`
	Reason          string               `json:"reason,omitempty"`
	Method          string               `json:"method,omitempty"`
	Path            string               `json:"path,omitempty"`
	When            string               `json:"when,omitempty"`
	Unless          string               `json:"unless,omitempty"`
	Audience        string               `json:"audience,omitempty"`
	Provider        string               `json:"provider,omitempty"`
	Scheme          string               `json:"scheme,omitempty"`
	Policy          string               `json:"policy,omitempty"`
	Permission      string               `json:"permission,omitempty"`
	ScopePermission string               `json:"scopePermission,omitempty"`
	Scope           string               `json:"scope,omitempty"`
	Tenant          bool                 `json:"tenant,omitempty"`
	Challenge       bool                 `json:"challenge,omitempty"`
	Confirmation    string               `json:"confirmation,omitempty"`
	Action          string               `json:"action,omitempty"`
	Resource        string               `json:"resource,omitempty"`
	InputType       string               `json:"inputType,omitempty"`
	OutputType      string               `json:"outputType,omitempty"`
	Public          bool                 `json:"public,omitempty"`
	InvalidateLocal bool                 `json:"invalidateLocal,omitempty"`
	InvokeMiB       int                  `json:"invokeMiB,omitempty"`
	Fields          []string             `json:"fields,omitempty"`
	Bind            map[string]string    `json:"bind,omitempty"`
	Output          []string             `json:"output,omitempty"`
	Rules           map[string]wire.Rule `json:"rules,omitempty"`
	Summary         map[string]wire.Rule `json:"summary,omitempty"`
	InputSources    map[string]string    `json:"inputSources,omitempty"`
	Snapshot        map[string]string    `json:"snapshot,omitempty"`
	Guarded         bool                 `json:"guarded,omitempty"`
	Validate        string               `json:"validate,omitempty"`
	SharedWhen      *gen.SharedSelector  `json:"sharedWhen,omitempty"`
	TenantFrom      *gen.TenantSelector  `json:"tenantFrom,omitempty"`
	TenantBatch     *gen.BatchSelector   `json:"tenantBatch,omitempty"`
	AwaitJob        string               `json:"awaitJob,omitempty"`
	BindingSource   string               `json:"bindingSource,omitempty"`
	Review          []string             `json:"review,omitempty"`
	Success         int                  `json:"success,omitempty"`
	Envelope        string               `json:"envelope,omitempty"`
	Idempotency     string               `json:"idempotency,omitempty"`
	Inbox           string               `json:"inbox,omitempty"`
}

// InspectMigration reads each checkout under the same read lock as the
// generator. Supplying a second host alone keeps the dependency fixed.
func InspectMigration(ctx context.Context, base, domain, candidate, nextDomain string) (MigrationInspection, error) {
	var report MigrationInspection
	if nextDomain != "" && (candidate == "" || domain == "") {
		return report, errors.New("compare-domain requires compare and domain")
	}
	var dep *inspectionSource
	if domain != "" {
		d, err := readInspection(ctx, domain, "domain", nextDomain != "")
		if err != nil {
			return report, err
		}
		dep = &d
	}
	inspect := func(dir, role string, historical bool) (MigrationInventory, error) {
		m, err := readInspection(ctx, dir, role, historical)
		if err != nil {
			return MigrationInventory{}, err
		}
		return m.inventory(dep)
	}
	before, err := inspect(base, "baseline", candidate != "")
	if err != nil {
		return report, err
	}
	report.Baseline = before
	report.Changes = []MigrationDifference{}
	if candidate == "" {
		return report, nil
	}
	if nextDomain != "" {
		d, err := readInspection(ctx, nextDomain, "compare-domain", false)
		if err != nil {
			return MigrationInspection{}, err
		}
		dep = &d
	}
	after, err := inspect(candidate, "candidate", false)
	if err != nil {
		return MigrationInspection{}, err
	}
	if before.Name != after.Name || before.Domain != after.Domain || before.Kind != after.Kind || before.Module != after.Module || before.DomainModule != after.DomainModule {
		return MigrationInspection{}, errors.New("cannot compare unrelated projects or dependencies")
	}
	report.Candidate = &after
	report.Changes = inspectionDiff(before, after)
	return report, nil
}

type inspectionSource struct {
	model
	parallelContractSHA256 string
	requires               map[string]string
	legacy                 map[string]string // old operation name -> declared idempotency
}

func readInspection(ctx context.Context, dir, role string, historical bool) (inspectionSource, error) {
	var src inspectionSource
	stage := declaration
	err := workspace.WithReadLock(ctx, dir, func() error {
		old, state, err := workspace.ReadFile(dir, retiredAPIFile, maxFile)
		if err != nil {
			return err
		}
		if state.Exists {
			stage = retiredAPIFile
			src, err = readLegacyInspection(dir, old, historical)
			return err
		}
		stage = "project declarations"
		syntax := gen.CurrentDSL
		if historical {
			syntax = gen.HistoricalBaseline
		}
		src.model, _, err = readDeclarations(dir, syntax)
		if err != nil || src.Kind != "system" {
			return err
		}
		stage = "go.mod"
		data, mod, err := workspace.ReadFile(dir, "go.mod", maxFile)
		if err != nil || !mod.Exists {
			return err
		}
		f, err := modfile.Parse("go.mod", data, nil)
		if err != nil || f.Module == nil || f.Module.Mod.Path != src.Module {
			return errors.New("invalid host module")
		}
		src.requires = map[string]string{}
		for _, r := range f.Require {
			if _, ok := src.requires[r.Mod.Path]; ok {
				return errors.New("duplicate require")
			}
			src.requires[r.Mod.Path] = r.Mod.Version
		}
		for _, r := range f.Replace {
			delete(src.requires, r.Old.Path)
		}
		for _, r := range f.Exclude {
			if src.requires[r.Mod.Path] == r.Mod.Version {
				delete(src.requires, r.Mod.Path)
			}
		}
		return nil
	})
	if err != nil {
		// Untrusted YAML diagnostics may contain file contents or absolute paths.
		return inspectionSource{}, fmt.Errorf("%s: cannot inspect %s; check workspace, declarations and pinned contracts", role, stage)
	}
	return src, nil
}

// A narrow reader for the retired v2 project input. Keep this out of the
// generator and never reinterpret adapter paths as operation declarations.
func readLegacyInspection(dir string, raw []byte, historical bool) (inspectionSource, error) {
	var src inspectionSource
	data, _, err := required(dir, declaration)
	if err != nil {
		return src, err
	}
	p, err := manifest.ParseV2(data)
	if err != nil {
		return src, err
	}
	tree, err := workspace.CaptureDirectory(dir, "contract")
	if err != nil {
		return src, err
	}
	invalid := errors.New("unsupported or ambiguous legacy declarations")
	if p.Kind != "domain" || p.Exposure != nil || slices.ContainsFunc(tree.Entries, func(e workspace.DirectoryEntry) bool {
		return strings.HasSuffix(e.Path, ".appkit")
	}) {
		return src, invalid
	}
	// Some contract-first releases already shipped the future SDK while
	// the old root still used api/http.yaml. Never merge the two declarations.
	// Extract old routes only for an explicit comparison with a replacement.
	if parallel, state, err := workspace.ReadFile(dir, APIFile, maxFile); err != nil {
		return src, err
	} else if state.Exists {
		if !historical {
			return src, invalid
		}
		src.parallelContractSHA256 = fmt.Sprintf("%x", sha256.Sum256(parallel))
	}
	var doc struct {
		Version    int
		Operations []struct {
			Name, Method, Path, Permission, Idempotency, Inbox string
			Input                                              map[string]string
			Output                                             []string
			Public, Challenge                                  bool
			Success                                            int
		}
		Protocols []protocol
	}
	if err := manifest.Strict(raw, &doc); err != nil || doc.Version != 1 || doc.Operations == nil {
		return src, invalid
	}
	src.Project = p
	src.legacy = map[string]string{}
	seen := map[string]bool{}
	for _, o := range doc.Operations {
		if !gen.ValidOperationName(o.Name) || seen[o.Name] || o.Path == "" || o.Input == nil || len(o.Output) == 0 || (o.Method != "GET" && o.Method != "POST") || o.Public != (o.Permission == "") {
			return src, invalid
		}
		seen[o.Name] = true
		src.legacy[o.Name] = o.Idempotency
		slices.Sort(o.Output)
		src.Operations = append(src.Operations, operation{Name: o.Name, Method: o.Method, Path: o.Path, Input: o.Input, Output: o.Output, Permission: o.Permission, Public: o.Public, Challenge: o.Challenge, Success: o.Success, Inbox: o.Inbox})
	}
	for _, g := range doc.Protocols {
		if !gen.ValidOperationName(g.Name) || seen[g.Name] || len(g.Routes) == 0 {
			return src, invalid
		}
		seen[g.Name] = true
		routes := map[string]bool{}
		for _, b := range g.Routes {
			if b.Pattern == "" || routes[b.Pattern] {
				return src, invalid
			}
			routes[b.Pattern] = true
		}
	}
	src.Protocols = doc.Protocols
	return src, nil
}

func (s inspectionSource) inventory(dep *inspectionSource) (MigrationInventory, error) {
	inv := MigrationInventory{Kind: s.Kind, Name: s.Project.Name(), Module: s.Module, Entries: []MigrationEntry{}, Review: []string{"static_only"}}
	sources := []inspectionSource{s}
	if dep != nil {
		if s.Kind != "system" || dep.Kind != "domain" || dep.Domain == s.System || !slices.ContainsFunc(s.Project.Modules, func(m manifest.Module) bool { return m.Path == dep.Module }) {
			return MigrationInventory{}, errors.New("expected a system and a distinct declared domain module")
		}
		sources = append(sources, *dep)
		inv.DomainModule = dep.Module
		inv.Domain = dep.Domain
	}
	if s.Kind == "system" {
		// Report local and exposed routes even on the old side, where the
		// declaring package may still be called by handwritten code.
		_, inv.Adapters = s.adapterBindings()
		inv.Review = append(inv.Review, "runtime_modules", "resolution_unverified")
		inv.Requires = map[string]string{}
		for _, m := range s.Project.Modules {
			inv.Requires[m.Path] = s.requires[m.Path]
			if s.requires[m.Path] == "" {
				inv.Review = append(inv.Review, "missing_pin")
			}
		}
	}
	if s.Deployment != nil {
		inv.Review = append(inv.Review, "deployment_roles")
	}
	targets := s.Targets
	if len(targets) == 0 {
		targets = []manifest.Target{{Name: s.Service(), Mode: "default", Exposure: s.Exposure}}
	}
	for _, src := range sources {
		if src.legacy != nil {
			inv.Review = append(inv.Review, "legacy_http")
			if src.parallelContractSHA256 != "" {
				inv.Review = append(inv.Review, "parallel_contract_unverified")
				inv.ParallelContractSHA256 = src.parallelContractSHA256
			}
		}
		if src.Exposure != nil && src.Module == s.Module {
			inv.Review = append(inv.Review, "explicit_exposure")
		}
		if len(src.Protocols) > 0 {
			inv.Review = append(inv.Review, "protocol_payloads")
		}
		if src.Embedded {
			inv.Review = append(inv.Review, "embedded_options")
		}
		if slices.ContainsFunc(src.Operations, func(o operation) bool { return o.Confirmation != "" }) {
			inv.Review = append(inv.Review, "confirmation_verifier")
		}
	}
	for _, target := range targets {
		t := MigrationTarget{Target: target.Name, Mode: target.Mode, Handlers: slices.Clone(target.Handlers), Assembly: target.Assembly, Presets: target.ExposurePresets, RequestGuard: target.RequestGuard, CommandFlags: target.CommandFlags}
		for i, h := range t.Handlers {
			if s.packages.adapters[h.Adapter].LocalHandlers() {
				t.Handlers[i].Module = h.Owner()
			}
		}
		if target.Tasks != nil {
			t.Tasks = &target.Tasks
		}
		if s.Deployment != nil && s.Deployment.Target == target.Name {
			t.Roles = map[string]string{}
			for _, m := range s.Deployment.Modules {
				t.Roles[m.Path] = m.Role
			}
		}
		if target.Session != nil {
			t.Ceiling = slices.Clone(target.Session.Permissions)
			slices.Sort(t.Ceiling)
		}
		if target.Exposure != nil {
			inv.Review = append(inv.Review, "explicit_exposure")
		}
		inv.Targets = append(inv.Targets, t)
		bindings := targetBindings(target, s.packages.httpSets[target.Name])
		for _, src := range sources {
			src.appendEntries(&inv, t, bindings)
		}
		for name, b := range bindings {
			row := MigrationEntry{Target: t.Target, Operation: name, Kind: "binding", Source: declaration, Status: "unverified", Reason: "missing_declaration"}
			b.apply(&row)
			inv.Entries = append(inv.Entries, row)
		}
	}
	for i := range inv.Entries {
		row := &inv.Entries[i]
		switch {
		case row.Status == "unverified":
			row.Next = "verify"
		case row.Kind != "operation" || len(row.Review) > 0:
			row.Next = "review"
		case row.InputType != "" || strings.HasSuffix(row.Source, ".appkit"):
			row.Next = "check_dsl"
		default:
			row.Next = "review"
		}
	}
	slices.Sort(inv.Review)
	inv.Review = slices.Compact(inv.Review)
	slices.SortFunc(inv.Targets, func(a, b MigrationTarget) int { return cmp.Compare(a.Target, b.Target) })
	slices.SortFunc(inv.Entries, func(a, b MigrationEntry) int {
		return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Operation, b.Operation), cmp.Compare(a.Method, b.Method), cmp.Compare(a.Path, b.Path))
	})
	return inv, nil
}

func liveSession(b manifest.HTTPExposure) bool {
	return b.Audience == "user" && b.Policy != "" && b.Provider != ""
}

type inspectionBinding struct {
	manifest.HTTPExposure
	route *gen.HTTPRoute
}

func targetBindings(t manifest.Target, set gen.HTTPSet) map[string]inspectionBinding {
	bindings := make(map[string]inspectionBinding, len(t.Exposure)+len(set.Routes))
	for name, b := range t.Exposure {
		bindings[name] = inspectionBinding{b, nil}
	}
	for i, r := range set.Routes {
		bindings[r.Operation] = inspectionBinding{manifest.HTTPExposure{Audience: set.Audience, Policy: set.Auth, Provider: t.Session.Provider}, &set.Routes[i]}
	}
	return bindings
}

func (b inspectionBinding) apply(row *MigrationEntry) {
	row.BindingSource = declaration
	row.Selection = "exposure"
	row.Audience, row.Provider, row.Scheme, row.Policy = b.Audience, b.Provider, b.Scheme, b.Policy
	if r := b.route; r != nil {
		row.BindingSource = r.Location
		row.Selection = "http"
		row.Middleware = r.Middleware
		row.Method, row.Path, row.Bind = r.Method, r.Path, r.Bind
	}
}

// Bind only the operations that the generated target selects. A dependency's
// standalone exposure never participates in host selection.
func (s inspectionSource) appendEntries(inv *MigrationInventory, t MigrationTarget, bindings map[string]inspectionBinding) {
	source := s.contractSource()
	for _, o := range s.Operations {
		name := s.Domain + "." + o.Name
		row := MigrationEntry{
			Target: t.Target, Operation: name, Kind: "operation", Source: source, Selection: "none", Status: "unmounted",
			Permission: o.Permission, ScopePermission: o.ScopePermission(), Scope: o.Scope, Tenant: s.Tenant,
			Public: o.Public, Challenge: o.Challenge, Confirmation: o.Confirmation, Resource: o.Resource,
			Method: o.Method, Path: o.Path, Action: o.Action, Fields: slices.Sorted(maps.Keys(o.Input)),
			InputSources: o.Input, Bind: o.Input, Output: o.Output, Rules: o.Rules, Summary: o.Summary,
			Success: o.Success, Envelope: "data", Idempotency: o.Idempotency(), Inbox: o.Inbox, AwaitJob: o.AwaitJob,
			Snapshot: o.Snapshot, Guarded: o.Guarded, Validate: o.Validate, InvalidateLocal: o.InvalidateLocal,
			SharedWhen: o.SharedWhen, TenantFrom: o.TenantFrom, TenantBatch: o.TenantBatch, InvokeMiB: o.InvokeMiB,
		}
		if o.Declaration != nil {
			row.Source = o.Declaration.Location
			row.InputType, row.OutputType = o.Declaration.Input, o.Declaration.Output
			row.InputSources = nil
			// A DSL operation alone does not declare a route.
			row.Method, row.Path, row.Bind = "", "", nil
		}
		if o.Paginated() {
			row.Envelope = "data[],pagination"
			if o.Summary != nil {
				row.Envelope += ",summary"
			}
		}
		if o.Invocation() {
			row.Envelope = "typed"
			row.Review = append(row.Review, "invocation_payload")
		}
		if o.ScopePermission() != "" || len(o.Snapshot) != 0 {
			row.Review = append(row.Review, "dynamic_scope")
		}
		if o.Confirmation != "" {
			row.Review = append(row.Review, "confirmation_verifier")
		}
		if s.Embedded {
			row.Review = append(row.Review, "embedded_options")
		}
		for _, rule := range o.Rules {
			if rule.Composite() {
				row.Review = append(row.Review, "nested_fields")
				break
			}
		}
		if b, ok := bindings[name]; ok {
			delete(bindings, name)
			if b.route != nil {
				if resolved, err := b.route.Resolve(map[string]operation{name: o}, t.Ceiling); err == nil {
					b.route = &resolved
				}
			}
			b.apply(&row)
			row.Status = "mounted"
			switch {
			case b.route != nil && b.route.Check(map[string]operation{name: o}, t.Ceiling) != nil:
				row.Status, row.Reason = "unverified", "contract_binding_mismatch"
			case b.route == nil && o.Declaration != nil:
				row.Status, row.Reason = "unverified", "http_contract_required"
			// CommandConfirmation accepts API credentials only for tenant scope.
			// The template binds platform and tenant-user (dispatch) to users.
			case o.Confirmation != "" && b.Audience != "user" && (b.Audience != "api" || o.Platform() || o.Dispatch()):
				row.Status, row.Reason = "unverified", "confirmation_audience_mismatch"
			case o.Public != (b.Audience == "public") || o.Handshake() && !liveSession(b.HTTPExposure):
				row.Status, row.Reason = "unverified", "audience_mismatch"
			}
		}
		if s.legacy != nil {
			row.Source, row.Envelope, row.Idempotency = retiredAPIFile, "flat", s.legacy[o.Name]
			row.Status, row.Reason = "unverified", "legacy_http"
		}
		if row.Audience == "api" {
			row.Review = append(row.Review, "signature")
		}
		inv.Entries = append(inv.Entries, row)
	}
	s.appendProtocols(inv, t, bindings)
}

func (s inspectionSource) appendProtocols(inv *MigrationInventory, t MigrationTarget, bindings map[string]inspectionBinding) {
	for _, g := range s.Protocols {
		name := s.Domain + "." + g.Name
		source := s.contractSource()
		if g.RPC != "" {
			for i, p := range s.Packages {
				// The generator assigns provider aliases by manifest index.
				if fmt.Sprintf("c%d", i) == g.RPC {
					source = strings.TrimPrefix(p.Path, s.Module+"/") + "/contract.yaml"
					break
				}
			}
		}
		for _, route := range g.Routes {
			method, path, hasMethod := strings.Cut(route.Pattern, " ")
			if !hasMethod {
				method, path = "", route.Pattern
			}
			row := MigrationEntry{
				Target: t.Target, Operation: name, Kind: "protocol", Source: source,
				Method: method, Path: path, When: g.When, Unless: g.Unless, Selection: "adapter",
				Status: "unverified", Reason: "protocol_adapter", Scheme: route.Scheme,
				Policy: route.Policy, Permission: route.Permission, Public: route.Public,
			}
			switch {
			case g.UserBound():
				row.Selection, row.Status, row.Reason = "none", "unmounted", ""
				if b, ok := bindings[name]; ok {
					delete(bindings, name)
					b.apply(&row)
					if b.route != nil || b.Audience != "user" {
						row.Status, row.Reason = "unverified", "protocol_binding_mismatch"
					} else {
						row.Status = "mounted"
					}
				}
				row.Review = append(row.Review, "protocol_payload")
			case route.Internal:
				row.Audience, row.Tenant, row.Permission = "internal", route.TenantRPC, route.RPCPermission
			case route.Public:
				row.Audience = "public"
			case route.Scheme != "":
				row.Audience = "signed"
				row.Review = append(row.Review, "signature")
			}
			if g.RPC != "" {
				row.Kind = "rpc"
			}
			if s.legacy != nil {
				row.Source, row.Status, row.Reason = retiredAPIFile, "unverified", "legacy_http"
			}
			inv.Entries = append(inv.Entries, row)
		}
	}
}

// One protocol may have several routes. Compare whole sorted groups rather
// than pairing individual routes by index or dropping duplicate operation IDs.
type MigrationDifference struct {
	Adapter   string `json:"adapter,omitempty"`
	Target    string `json:"target,omitempty"`
	Operation string `json:"operation,omitempty"`
	Change    string `json:"change"`
}

func inspectionDiff(before, after MigrationInventory) []MigrationDifference {
	changes := []MigrationDifference{}
	// Keep declaration order inside each adapter. Reordering routes is
	// observable in the host even when all method/path pairs are unchanged.
	adapters := map[string][2][]AdapterBinding{}
	for side, inv := range []MigrationInventory{before, after} {
		for _, a := range inv.Adapters {
			pair := adapters[a.Adapter]
			pair[side] = append(pair[side], a)
			adapters[a.Adapter] = pair
		}
	}
	for _, name := range slices.Sorted(maps.Keys(adapters)) {
		pair := adapters[name]
		if !reflect.DeepEqual(pair[0], pair[1]) {
			changes = append(changes, MigrationDifference{Adapter: name, Change: "adapter_changed"})
		}
	}
	if !maps.Equal(before.Requires, after.Requires) {
		changes = append(changes, MigrationDifference{Change: "requirements_changed"})
	}
	if !slices.Equal(before.Review, after.Review) {
		changes = append(changes, MigrationDifference{Change: "review_changed"})
	}
	targets := map[string][2]*MigrationTarget{}
	groups := map[[2]string][2][]MigrationEntry{}
	for side, inv := range []MigrationInventory{before, after} {
		for _, t := range inv.Targets {
			pair := targets[t.Target]
			pair[side] = &t
			targets[t.Target] = pair
		}
		for _, e := range inv.Entries {
			key := [2]string{e.Target, e.Operation}
			pair := groups[key]
			pair[side] = append(pair[side], e)
			groups[key] = pair
		}
	}
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		pair := targets[name]
		if !reflect.DeepEqual(pair[0], pair[1]) {
			changes = append(changes, MigrationDifference{Target: name, Change: "target_changed"})
		}
	}
	for _, key := range slices.SortedFunc(maps.Keys(groups), func(a, b [2]string) int { return slices.Compare(a[:], b[:]) }) {
		a, b := groups[key][0], groups[key][1]
		if reflect.DeepEqual(a, b) {
			continue
		}
		change := "changed"
		switch {
		case len(a) == 0:
			change = "added"
		case len(b) == 0:
			change = "removed"
		case len(a) == 1 && len(b) == 1 && a[0].Status != b[0].Status:
			change = b[0].Status
		}
		changes = append(changes, MigrationDifference{Target: key[0], Operation: key[1], Change: change})
	}
	return changes
}
