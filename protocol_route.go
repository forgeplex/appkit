package appkit

import (
	"fmt"
	"net/http"
	"strings"
)

// ProtocolRoute is generated from an existing public or signed domain
// handler. Pattern and access are assertions, never overrides.
type ProtocolRoute struct {
	Protocol       string // module.Name
	Pattern        string
	Public         bool
	Scheme, Policy string
}

// ExposeProtocols selects an exact set of protocol handlers on an already
// assembled module. Use "" for the default listener or the name of its
// SurfaceOperations listener. All other implicit mounts of the selected
// modules are suppressed, including probes, internal RPC and late mounts.
// Operation bindings are independent and still require their own policy.
func ExposeProtocols(surface string, first ProtocolRoute, others ...ProtocolRoute) Option {
	snapshot := append([]ProtocolRoute{first}, others...)
	return func(c *appConfig) {
		for _, route := range snapshot {
			c.protocols = append(c.protocols, selectedProtocol{ProtocolRoute: route, surface: surface})
		}
	}
}

type selectedProtocol struct {
	ProtocolRoute
	surface            string
	service            string // empty only for ExposeProtocols, which retains its single-listener contract
	disabled, required bool
}

// Compare the complete declaration before applying either selection. A
// protocol can have multiple patterns, each with its own immutable access.
// Every service exposing it must take the entire group, even when disabled.
func (r *Registry) configureProtocols(cfg *appConfig, declared map[string]bool) error {
	if len(cfg.protocols) == 0 {
		return nil
	}
	r.protocols = make(map[string]map[string][]selectedProtocol)
	r.protocolEntries = make(map[string]bool)
	generated := map[string]bool{}
	type projection struct{ protocol, surface, service string }
	projected := map[projection]int{}
	groupSize := map[string]int{}
	paths := map[[2]string]ProtocolRoute{}
	muxes := map[string]*http.ServeMux{}
	for _, p := range cfg.protocols {
		module, name, ok := strings.Cut(p.Protocol, ".")
		if !ok || module == "all" || validateBindingName(module) != nil || name == "" || strings.Contains(name, ".") || p.Pattern == "" ||
			(p.Public && (p.Scheme != "" || p.Policy != "")) || (!p.Public && (!validPolicyName(p.Scheme) || !validPolicyName(p.Policy))) {
			return fmt.Errorf("appkit: invalid protocol selection %q", p.Protocol)
		}
		if previous, ok := generated[module]; ok && previous != (p.service != "") {
			return fmt.Errorf("appkit: cannot mix ExposeProtocols and DeclareHTTP for module %q", module)
		}
		generated[module] = p.service != ""
		if p.service != "" {
			if !validHTTPModule(module) || !validPolicyName(name) {
				return fmt.Errorf("appkit: invalid HTTP protocol %q", p.Protocol)
			}
			// A request guard protects the entire listener. Filtering a
			// domain must not unguard local handlers that share its entry.
			if p.surface != "" {
				r.protocolEntries[p.surface] = true
			}
			key := [2]string{module, p.Pattern}
			if prev, ok := paths[key]; !ok {
				paths[key] = p.ProtocolRoute
				groupSize[p.Protocol]++
			} else if prev != p.ProtocolRoute {
				return fmt.Errorf("appkit: inconsistent protocol or access for %s %s", module, p.Pattern)
			}
			if muxes[p.surface] == nil {
				muxes[p.surface] = http.NewServeMux()
			}
			if err := checkProtocolPattern(muxes[p.surface], p); err != nil {
				return err
			}
			projected[projection{p.Protocol, p.surface, p.service}]++
		}
		declared[module] = true
		if !operationTarget(cfg.target, module) {
			if p.required {
				return fmt.Errorf("appkit: HTTP service %q requires enabled module %q", p.service, module)
			}
			continue
		}
		if r.protocols[module] == nil {
			r.protocols[module] = map[string][]selectedProtocol{}
		}
		// The empty map is significant: deselecting the last service must not
		// expose the domain's other mounts, including internal RPC and late Setup.
		if p.disabled {
			continue
		}
		routes := r.protocols[module]
		if p.service == "" && len(routes[p.Pattern]) != 0 {
			return fmt.Errorf("appkit: duplicate protocol %s %s", module, p.Pattern)
		}
		routes[p.Pattern] = append(routes[p.Pattern], p)
	}
	// Each mux rejected duplicate patterns and paths fixed the access of
	// every distinct member. Equal cardinality now proves set equality
	// with the full group, irrespective of declaration order.
	for group, n := range projected {
		if n != groupSize[group.protocol] {
			return fmt.Errorf("appkit: incomplete protocol %s on entry %q in service %q", group.protocol, group.surface, group.service)
		}
	}
	return nil
}

func checkProtocolPattern(mux *http.ServeMux, p selectedProtocol) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("appkit: conflicting or invalid protocol %q on entry %q: %v", p.Protocol, p.surface, v)
		}
	}()
	method, path, ok := strings.Cut(p.Pattern, " ")
	if !ok || method == "" || !strings.HasPrefix(path, "/") {
		return fmt.Errorf("appkit: invalid HTTP pattern for protocol %q", p.Protocol)
	}
	mux.Handle(p.Pattern, http.NotFoundHandler())
	return nil
}

// A selected domain owns only its declared operations and explicit protocols.
// Its implicit routes, including local System handlers, are not active.
func (r *Registry) selectsHTTP(module string) bool {
	return r.operationSurfaces[module] != "" || r.protocols[module] != nil
}

// Run after Register and again after Setup. Never forward through a second
// mux: another, more specific route on that mux could intercept a selection.
func (r *Registry) selectOperationRoutes(httpEnabled bool) error {
	if r.operationErr != nil {
		return r.operationErr
	}
	if len(r.operationSurfaces) == 0 && len(r.protocols) == 0 {
		return nil
	}
	matched := make(map[[2]string]bool)
	// One source route may produce several destinations. Preserve its handler
	// and registration ordinal, then validate each listener as usual.
	kept := make([]mountReg, 0, len(r.mounts))
	for _, m := range r.mounts {
		if m.operation {
			m.surface = r.operationSurfaces[m.module]
		}
		if m.operation || !r.selectsHTTP(m.module) {
			kept = append(kept, m)
			continue
		}
		routes := r.protocols[m.module][m.pattern]
		if len(routes) == 0 {
			continue
		}
		key := [2]string{m.module, m.pattern}
		if m.protocol {
			// This destination was already checked and projected before Setup.
			matched[key] = true
			kept = append(kept, m)
			continue
		}
		if matched[key] {
			return fmt.Errorf("appkit: repeated protocol %s %s", routes[0].Protocol, m.pattern)
		}
		matched[key] = true
		for _, p := range routes {
			if err := p.checkSource(m, r.operationSurfaces[m.module], httpEnabled); err != nil {
				return err
			}
			binding := m
			binding.surface, binding.protocol = p.surface, true
			kept = append(kept, binding)
		}
	}
	r.mounts = kept
	for module, routes := range r.protocols {
		for pattern, list := range routes {
			if !matched[[2]string{module, pattern}] {
				return fmt.Errorf("appkit: missing protocol %s %s", list[0].Protocol, pattern)
			}
		}
	}
	return nil
}

// A source already mounted on a named listener cannot be moved away from
// that listener's middleware. ExposeProtocols still requires its original
// SurfaceOperations assignment. Application entries are explicitly bound.
func (p selectedProtocol) checkSource(m mountReg, operationSurface string, httpEnabled bool) error {
	if (p.service == "" && p.surface != operationSurface) || (p.surface == "" && !httpEnabled) || (m.surface != "" && m.surface != p.surface) {
		return fmt.Errorf("appkit: wrong listener for protocol %s", p.Protocol)
	}
	if p.Public && m.security != routePublic || !p.Public && (m.security != routeAuthScheme || m.authScheme != p.Scheme || m.authPolicy != p.Policy) {
		return fmt.Errorf("appkit: access changed for protocol %s", p.Protocol)
	}
	return nil
}
