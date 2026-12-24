package appkit

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// HTTPBinding is one generated application entry/service declaration.
// Entry is "" for the default listener, otherwise a Surface name. Service is
// the exact adapter path. Module owns its local Handler, and is empty for a
// service consisting solely of references to existing domain Protocols.
type HTTPBinding struct {
	Entry, Service, Module string
	Protocols              []ProtocolRoute
}

// DeclareHTTP supplies the generated application allowlist. It does not create
// listeners, construct modules or change their permissions. The same service
// can appear on multiple entries with the same owner and protocol references.
func DeclareHTTP(bindings ...HTTPBinding) Option {
	snapshot := slices.Clone(bindings)
	for i := range snapshot {
		snapshot[i].Protocols = slices.Clone(snapshot[i].Protocols)
	}
	return func(c *appConfig) { c.httpBindings = append(c.httpBindings, snapshot...) }
}

// HTTPSelection selects one declared entry. Nil Services selects all services
// on the entry, subject to the existing module selection. A non-nil slice
// must name at least one service and each named service must be available.
type HTTPSelection struct {
	Entry    string
	Services []string
}

// SelectHTTP narrows the generated allowlist once, independently of option
// order. Omitting it selects all declared entries. SelectHTTP() selects none.
// It does not turn off the default listener, probes, unrelated domains, or
// explicitly exposed operations. Use Headless to disable the default listener.
func SelectHTTP(entries ...HTTPSelection) Option {
	snapshot := slices.Clone(entries)
	for i := range snapshot {
		snapshot[i].Services = slices.Clone(snapshot[i].Services)
	}
	return func(c *appConfig) { c.httpSelections = append(c.httpSelections, snapshot) }
}

type httpService struct {
	module             string
	entries            []string
	required, attached bool
}

// HTTPEntries returns a private copy of the selected entry names in
// declaration order for the current module's generated BindModuleHTTP
// callback. An empty result means to skip this Handler, including its Setup.
func (r *Registry) HTTPEntries(service string) []string {
	if !r.registeringModule || r.registered {
		panic("appkit: HTTPEntries outside Register")
	}
	s := r.httpServices[service]
	if s == nil || s.module != r.current {
		r.RequireRuntime(fmt.Errorf("appkit: undeclared HTTP service %q for module %q", service, r.current))
		return nil
	}
	s.attached = true
	return slices.Clone(s.entries)
}

// Validate the whole plan before filtering. A disabled entry must not hide
// conflicting ownership, duplicate destinations, or a weaker protocol policy.
func (r *Registry) configureHTTP(cfg *appConfig) error {
	if len(cfg.httpSelections) > 1 {
		return fmt.Errorf("appkit: duplicate SelectHTTP")
	}
	if len(cfg.httpBindings) == 0 && len(cfg.httpSelections) == 0 {
		return nil
	}
	entries := map[string]map[string]bool{}
	services := map[string]HTTPBinding{}
	r.httpServices = map[string]*httpService{}
	for _, b := range cfg.httpBindings {
		if b.Entry == "default" || b.Entry != "" && validateBindingName(b.Entry) != nil {
			return fmt.Errorf("appkit: invalid HTTP entry %q", b.Entry)
		}
		if !validHTTPService(b.Service) {
			return fmt.Errorf("appkit: invalid HTTP service %q", b.Service)
		}
		if b.Module == "" && len(b.Protocols) == 0 || b.Module != "" && !validHTTPModule(b.Module) {
			return fmt.Errorf("appkit: invalid module %q for HTTP service %q", b.Module, b.Service)
		}
		if entries[b.Entry] == nil {
			entries[b.Entry] = map[string]bool{}
		}
		if entries[b.Entry][b.Service] {
			return fmt.Errorf("appkit: duplicate HTTP service %q on entry %q", b.Service, b.Entry)
		}
		entries[b.Entry][b.Service] = true
		if previous, ok := services[b.Service]; ok && (previous.Module != b.Module || !slices.Equal(previous.Protocols, b.Protocols)) {
			return fmt.Errorf("appkit: inconsistent module or protocols for HTTP service %q", b.Service)
		}
		services[b.Service] = b
		if b.Module != "" {
			r.httpServices[b.Service] = &httpService{module: b.Module}
		}
	}
	selected := map[string]map[string]bool{}
	if len(cfg.httpSelections) > 0 {
		for _, e := range cfg.httpSelections[0] {
			if entries[e.Entry] == nil {
				return fmt.Errorf("appkit: undeclared HTTP entry %q", e.Entry)
			}
			if _, duplicate := selected[e.Entry]; duplicate {
				return fmt.Errorf("appkit: duplicate HTTP entry selection %q", e.Entry)
			}
			if e.Services != nil && len(e.Services) == 0 {
				return fmt.Errorf("appkit: empty HTTP services on entry %q; use SelectHTTP() for none", e.Entry)
			}
			var services map[string]bool
			if e.Services != nil {
				services = make(map[string]bool, len(e.Services))
			}
			for _, name := range e.Services {
				if !entries[e.Entry][name] {
					return fmt.Errorf("appkit: undeclared HTTP service %q on entry %q", name, e.Entry)
				}
				if services[name] {
					return fmt.Errorf("appkit: duplicate HTTP service selection %q on entry %q", name, e.Entry)
				}
				services[name] = true
			}
			selected[e.Entry] = services
		}
	}
	for _, b := range cfg.httpBindings {
		names, chosen := selected[b.Entry]
		active := len(cfg.httpSelections) == 0 || chosen && (names == nil || names[b.Service])
		if active && b.Module != "" {
			s := r.httpServices[b.Service]
			s.entries = append(s.entries, b.Entry)
			s.required = s.required || names != nil
		}
		for _, p := range b.Protocols {
			cfg.protocols = append(cfg.protocols, selectedProtocol{ProtocolRoute: p, surface: b.Entry, service: b.Service, disabled: !active, required: active && names != nil})
		}
	}
	return nil
}

func validHTTPModule(module string) bool {
	return validateBindingName(module) == nil && module != "all" && module != "remote" && module != "appkit-bus"
}

func validHTTPService(service string) bool {
	if !fs.ValidPath(service) {
		return false
	}
	for part := range strings.SplitSeq(service, "/") {
		if strings.HasPrefix(part, ".") || part == "vendor" {
			return false
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", c)) {
				return false
			}
		}
	}
	return true
}

// Optional local modules may be absent, filtered by Target, or explicitly
// restricted. An exact service request must never silently turn into a subset.
func (a *App) validateHTTPEntries() error {
	for _, b := range a.cfg.httpBindings {
		s := a.reg.httpServices[b.Service]
		if s == nil || !slices.Contains(s.entries, b.Entry) {
			continue
		}
		if !s.attached {
			if s.required {
				return fmt.Errorf("appkit: HTTP service %q requires enabled module %q", b.Service, s.module)
			}
			if operationTarget(a.cfg.target, s.module) && a.reg.httpRestrictions[s.module] == "" && !a.reg.selectsHTTP(s.module) && slices.ContainsFunc(a.modules, func(m Module) bool { return m.Name() == s.module }) {
				return fmt.Errorf("appkit: missing generated HTTP registration for service %q in module %q", b.Service, s.module)
			}
			continue
		}
		if b.Entry == "" {
			if !a.cfg.httpEnabled {
				return fmt.Errorf("appkit: HTTP service %q needs the default listener, incompatible with Headless", b.Service)
			}
		} else if !slices.ContainsFunc(a.cfg.surfaces, func(sc surfaceConfig) bool { return sc.name == b.Entry }) {
			return fmt.Errorf("appkit: undeclared HTTP Surface %q for service %q", b.Entry, b.Service)
		}
	}
	return nil
}
