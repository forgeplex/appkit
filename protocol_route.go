package appkit

import (
	"fmt"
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
	surface string
}

func (r *Registry) configureProtocols(cfg *appConfig, declared map[string]bool) error {
	if len(cfg.protocols) == 0 {
		return nil
	}
	r.protocols = make(map[string]map[string]selectedProtocol)
	for _, p := range cfg.protocols {
		module, name, ok := strings.Cut(p.Protocol, ".")
		if !ok || module == "all" || validateBindingName(module) != nil || name == "" || strings.Contains(name, ".") || p.Pattern == "" ||
			(p.Public && (p.Scheme != "" || p.Policy != "")) || (!p.Public && (!validPolicyName(p.Scheme) || !validPolicyName(p.Policy))) {
			return fmt.Errorf("appkit: invalid protocol selection %q", p.Protocol)
		}
		declared[module] = true
		if !operationTarget(cfg.target, module) {
			continue
		}
		if r.protocols[module] == nil {
			r.protocols[module] = map[string]selectedProtocol{}
		}
		if _, exists := r.protocols[module][p.Pattern]; exists {
			return fmt.Errorf("appkit: duplicate protocol %s %s", module, p.Pattern)
		}
		r.protocols[module][p.Pattern] = p
	}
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
	// Reject an invalid declaration before filtering or mutating the mounts.
	if r.operationErr != nil {
		return r.operationErr
	}
	if len(r.operationSurfaces) == 0 && len(r.protocols) == 0 {
		return nil
	}
	matched := make(map[[2]string]bool)
	kept := r.mounts[:0]
	for _, m := range r.mounts {
		surface := r.operationSurfaces[m.module]
		selected := r.protocols[m.module]
		if m.operation {
			m.surface = surface
		} else if r.selectsHTTP(m.module) {
			p, ok := selected[m.pattern]
			if !ok {
				continue
			}
			if p.surface != surface || (surface == "" && !httpEnabled) || (m.surface != "" && m.surface != surface) {
				return fmt.Errorf("appkit: wrong listener for protocol %s", p.Protocol)
			}
			if p.Public && m.security != routePublic || !p.Public && (m.security != routeAuthScheme || m.authScheme != p.Scheme || m.authPolicy != p.Policy) {
				return fmt.Errorf("appkit: access changed for protocol %s", p.Protocol)
			}
			m.surface = surface
			key := [2]string{m.module, m.pattern}
			if matched[key] {
				return fmt.Errorf("appkit: repeated protocol %s %s", p.Protocol, m.pattern)
			}
			matched[key] = true
		}
		kept = append(kept, m)
	}
	clear(r.mounts[len(kept):])
	r.mounts = kept
	for module, routes := range r.protocols {
		for pattern, p := range routes {
			if !matched[[2]string{module, pattern}] {
				return fmt.Errorf("appkit: missing protocol %s %s", p.Protocol, pattern)
			}
		}
	}
	return nil
}
