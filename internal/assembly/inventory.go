package assembly

import "github.com/forgeplex/appkit/internal/manifest"

// Inventory counts declarations before target selection. A protocol group
// can have several bindings. Framework probes have no user adapter.
type Inventory struct {
	ReadinessBindings int `json:"readinessBindings,omitempty"`
	RPCBindings       int `json:"rpcBindings,omitempty"`
	Reads             int `json:"reads"`
	Writes            int `json:"writes"`
	Inboxes           int `json:"inboxes"`
	AdapterGroups     int `json:"adapterGroups"`
	AdapterBindings   int `json:"adapterBindings"`
	LivenessBindings  int `json:"livenessBindings"`
}

// CountDeclarations uses the generator's input resolution without rendering
// code, loading application packages or inferring exposure from HTTP paths.
func CountDeclarations(dir string, p *manifest.Project) (Inventory, error) {
	api, _, err := applicationInput(dir, p)
	if err != nil {
		return Inventory{}, err
	}
	m, _, err := resolveWorkspace(dir, p, api)
	if err != nil {
		return Inventory{}, err
	}
	var counts Inventory
	if m.DefaultProbe() {
		if m.Postgres {
			counts.ReadinessBindings++
		} else {
			counts.LivenessBindings++
		}
	}
	for _, op := range m.Operations {
		if op.Write() {
			counts.Writes++
		} else {
			counts.Reads++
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
		counts.AdapterBindings += len(g.Routes)
	}
	return counts, nil
}
