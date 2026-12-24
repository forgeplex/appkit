package assembly

import (
	"maps"
	"slices"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// Inventory counts declarations before target selection. A protocol group
// can have several bindings. Framework probes have no user adapter.
type Inventory struct {
	Invocations       int `json:"invocations,omitempty"`
	ReadinessBindings int `json:"readinessBindings,omitempty"`
	RPCBindings       int `json:"rpcBindings,omitempty"`
	Reads             int `json:"reads"`
	Writes            int `json:"writes"`
	Inboxes           int `json:"inboxes"`
	AdapterGroups     int `json:"adapterGroups"`
	AdapterBindings   int `json:"adapterBindings"`
	LivenessBindings  int `json:"livenessBindings"`
}

// AdapterBinding identifies a single user-supplied handler binding before
// target selection. Generated probes and RPCs never require an adapter.
type AdapterBinding struct {
	// VerifiedModule identifies a domain registration whose generated
	// mount and response checker both match this declaration.
	VerifiedModule string `json:"-"`

	Middleware  []string             `json:"middleware,omitempty"`
	Bind        map[string]string    `json:"-"`
	InputFields map[string]wire.Rule `json:"-"`
	Responses   []gen.HTTPResponse   `json:"responses,omitempty"`

	Source        string `json:"source,omitempty"`
	Line          int    `json:"line,omitempty"`
	Doc           string `json:"doc,omitempty"`
	Input         string `json:"input,omitempty"`
	Output        string `json:"output,omitempty"`
	Adapter       string `json:"adapter,omitempty"`
	Handler       string `json:"handler,omitempty"`
	Expose        string `json:"expose,omitempty"`
	Authenticated bool   `json:"authenticated,omitempty"`
	Group         string `json:"group"`
	Pattern       string `json:"pattern"`
	Permission    string `json:"permission,omitempty"`
	Internal      bool   `json:"internal,omitempty"`
	Public        bool   `json:"public,omitempty"`
	Scheme        string `json:"scheme,omitempty"`
	Policy        string `json:"policy,omitempty"`
	When          string `json:"when,omitempty"`
	Unless        string `json:"unless,omitempty"`
}

// InspectDeclarations uses the generator's input resolution and compares source files
// with fresh output. No application package is loaded or executed.
func InspectDeclarations(dir string, p *manifest.Project) (Inventory, []AdapterBinding, []MountCandidate, error) {
	api, _, err := applicationInput(dir, p)
	if err != nil {
		return Inventory{}, nil, nil, err
	}
	m, _, err := resolveWorkspace(dir, p, api)
	if err != nil {
		return Inventory{}, nil, nil, err
	}
	var counts Inventory
	var adapters []AdapterBinding
	if m.DefaultProbe() {
		if m.Postgres {
			counts.ReadinessBindings++
		} else {
			counts.LivenessBindings++
		}
	}
	for _, op := range m.Operations {
		if op.Kind == "query" {
			counts.Reads++
		} else if op.Write() {
			counts.Writes++
		} else {
			counts.Invocations++
		}
		if op.Inbox != "" {
			counts.Inboxes++
		}
	}
	for _, g := range m.Protocols {
		if g.RPC != "" {
			counts.RPCBindings += len(g.Routes)
			continue
		}
		if g.Readiness() {
			counts.ReadinessBindings += len(g.Routes)
			continue
		}
		if g.Liveness() {
			counts.LivenessBindings += len(g.Routes)
			continue
		}
		counts.AdapterGroups++
		for _, b := range g.Routes {
			adapters = append(adapters, AdapterBinding{
				Group: g.Name, Pattern: b.Pattern, Permission: b.Permission, Doc: b.Doc, Responses: b.Responses,
				Internal: b.Internal, Public: b.Public, Scheme: b.Scheme, Policy: b.Policy,
				When: g.When, Unless: g.Unless,
			})
		}
	}
	groups, local := m.adapterBindings()
	counts.AdapterGroups += groups
	adapters = append(adapters, local...)
	counts.AdapterBindings = len(adapters)
	generated, err := m.renderFiles()
	if err != nil {
		return Inventory{}, nil, nil, err
	}
	const module, checker = "internal/module/module.go", "internal/http/handler.go"
	verify := p.Kind == "domain" && len(generated[module]) > 0 && len(generated[checker]) > 0
	sites, err := mountCandidates(dir, generated)
	if err != nil {
		return Inventory{}, nil, nil, err
	}
	if verify && generated[module] == nil && generated[checker] == nil {
		for i, b := range adapters {
			if b.Adapter == "" {
				adapters[i].VerifiedModule = module
			}
		}
	}
	return counts, adapters, sites, nil
}

// EventInputs shares the generator's domain, package and Inbox resolution.
// Callers holding a workspace read lock can inspect source sites alongside it.
func EventInputs(dir string) (*manifest.Project, []gen.EventDeclaration, []gen.Operation, []workspace.File, error) {
	m, snapshot, err := readSources(dir)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return m.Project, m.events, m.Operations, snapshot, nil
}

func (b AdapterBinding) GeneratedFile() string { return b.Adapter + "/" + adapterFile }

func (m model) adapterBindings() (groups int, adapters []AdapterBinding) {
	for _, key := range slices.Sorted(maps.Keys(m.packages.adapters)) {
		last := ""
		set := m.packages.adapters[key]
		for _, r := range set.Routes {
			if last != r.Service {
				groups++
				last = r.Service
			}
			b := r.Access
			adapters = append(adapters, AdapterBinding{
				Source: r.Source, Line: r.Line, Doc: r.Doc, Input: r.Input, Output: b.OutputType(),
				Bind: r.Bind, InputFields: set.Types[r.Input], Responses: b.Responses, When: r.When, Middleware: r.Middleware,
				Group: r.Service, Pattern: r.Pattern(), Permission: b.Permission,
				Public: b.Public, Authenticated: b.Authenticated, Scheme: b.Scheme,
				Policy: b.Policy, Adapter: key, Handler: r.Handler, Expose: r.Expose,
			})
		}
	}
	return groups, adapters
}
