package appkit

import (
	"context"
	"fmt"
	"github.com/forgeplex/appkit/apperr"
	"net/http"
	"slices"
	"strings"
)

// OperationBinding is supplied by a host for a single generated operation.
// The key is module.Operation. An absent binding never creates an HTTP route.
type OperationBinding struct {
	Operation string
	Audience  string
	Provider  string // Required for API and user session policies. Names the policy owner.
	Scheme    string
	Policy    string
}

// UserSessionRequest is an isolated snapshot for a live session check.
// RemoteAddr is the connection peer. ForwardedFor and RealIP are untrusted
// header values, in wire order. Only the host knows its trusted proxies.
type UserSessionRequest struct {
	Method, Path string
	RemoteAddr   string
	ForwardedFor []string
	RealIP       []string
}

// UserSessionPolicy registers a host-owned live check for user operations.
// The check runs after permission verification and before reading the body,
// including on retries. It can reject a request but cannot replace its actor,
// change its payload or dispatch the handler.
func (r *Registry) UserSessionPolicy(name string, check func(ctx context.Context, request UserSessionRequest) error) {
	r.guardWritable("UserSessionPolicy")
	if !r.registeringModule || r.registered {
		panic("appkit: UserSessionPolicy outside Register")
	}
	if !validPolicyName(name) || check == nil || r.userSessions[name].verify != nil {
		if r.inspectOps != nil && r.userSessions[name].verify != nil {
			for key, binding := range r.operations {
				if binding.Audience == "user" && binding.Policy == name {
					r.inspectOps.issue(key, "session_duplicate")
				}
			}
		}
		r.RequireRuntime(fmt.Errorf("appkit: invalid or repeated user session policy %q", name))
		return
	}
	if r.userSessions == nil {
		r.userSessions = make(map[string]sessionPolicy)
	}
	r.userSessions[name] = sessionPolicy{provider: r.current, verify: check}
}

type sessionPolicy struct {
	provider string
	verify   func(context.Context, UserSessionRequest) error
}

func validPolicyName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name
}

// ExposeOperations is the host's explicit allowlist, independent of module selection.
func ExposeOperations(bindings ...OperationBinding) Option {
	snapshot := slices.Clone(bindings)
	return func(c *appConfig) { c.operations = append(c.operations, snapshot...) }
}

func operationTarget(target, module string) bool {
	return target == "all" || strings.TrimSpace(target) == "" || slices.ContainsFunc(strings.Split(target, ","), func(name string) bool { return strings.TrimSpace(name) == module })
}
func (r *Registry) configureOperations(cfg *appConfig) {
	target := cfg.target
	r.contractRoutes = make(map[string]contractRoute)
	for _, route := range cfg.contractRoutes {
		if route.Binding.Audience != "user" || route.Binding.Policy == "" {
			r.operationErr = fmt.Errorf("appkit: contract route %q requires a user session policy", route.Binding.Operation)
			return
		}
		r.contractRoutes[route.Binding.Operation] = route
	}
	declared := map[string]bool{}
	r.operations = map[string]OperationBinding{}
	r.boundOperations = map[string]bool{}
	seen := map[string]bool{}
	for _, b := range cfg.operations {
		module, op, ok := strings.Cut(b.Operation, ".")
		if !ok || module == "" || op == "" || strings.Contains(op, ".") {
			r.operationErr = fmt.Errorf("appkit: invalid operation %q", b.Operation)
			return
		}
		if seen[b.Operation] {
			r.operationErr = fmt.Errorf("appkit: duplicate operation binding %q", b.Operation)
			return
		}
		seen[b.Operation] = true
		declared[module] = true
		requiresProvider := b.Audience == "api" || b.Audience == "user" && b.Policy != ""
		if requiresProvider != (b.Provider != "") || b.Provider != "" && (b.Provider == "all" || validateBindingName(b.Provider) != nil || strings.Contains(b.Provider, ".")) {
			r.operationErr = fmt.Errorf("appkit: invalid policy provider for operation %q", b.Operation)
			return
		}
		switch b.Audience {
		case "user":
			if b.Scheme != "" || b.Policy != "" && !validPolicyName(b.Policy) {
				r.operationErr = fmt.Errorf("appkit: unexpected user session policy for %q", b.Operation)
				return
			}
		case "service", "public":
			if b.Scheme != "" || b.Policy != "" {
				r.operationErr = fmt.Errorf("appkit: unexpected API policy for %q", b.Operation)
				return
			}
		case "api":
			if !validPolicyName(b.Scheme) || !validPolicyName(b.Policy) {
				r.operationErr = fmt.Errorf("appkit: invalid API provider, scheme or policy for %q", b.Operation)
				return
			}
		default:
			r.operationErr = fmt.Errorf("appkit: unknown audience for %q", b.Operation)
			return
		}
		// Validate the full declaration above, but only active bindings can
		// require a listener or participate in registration and preflight.
		if !operationTarget(target, module) || (requiresProvider && !operationTarget(target, b.Provider)) {
			continue
		}
		r.operations[b.Operation] = b
	}
	if err := r.configureHTTP(cfg); err != nil {
		r.operationErr = err
		return
	}
	if err := r.configureProtocols(cfg, declared); err != nil {
		r.operationErr = err
		return
	}
	for _, surface := range cfg.surfaces {
		for _, module := range surface.operationModules {
			if cfg.httpEnabled {
				r.operationErr = fmt.Errorf("appkit: SurfaceOperations requires Headless")
				return
			}
			if !declared[module] || module == "all" || validateBindingName(module) != nil {
				r.operationErr = fmt.Errorf("appkit: invalid or undeclared operation module %q", module)
				return
			}
			if r.operationSurfaces == nil {
				r.operationSurfaces = map[string]string{}
			}
			if _, ok := r.operationSurfaces[module]; ok {
				r.operationErr = fmt.Errorf("appkit: duplicate operation surface for %q", module)
				return
			}
			r.operationSurfaces[module] = surface.name
		}
	}
	// SurfaceOperations wraps the entire listener, including local handlers,
	// even when -target filters out the domain. Check explicit assignments
	// against every declaration without requiring an inactive listener.
	for _, p := range cfg.protocols {
		module, _, _ := strings.Cut(p.Protocol, ".")
		if surface, assigned := r.operationSurfaces[module]; assigned && surface != p.surface && p.service == "" {
			r.operationErr = fmt.Errorf("appkit: wrong listener for protocol %s: assigned %q, declared %q", p.Protocol, surface, p.surface)
			return
		}
	}
}

// Record an attempted registration even when the host did not expose it.
// The selected map, including target and provider filtering, is shared by
// both startup and inspection.
func (r *Registry) selectedOperation(key string) (OperationBinding, bool) {
	if r.inspectOps != nil {
		r.inspectOps.entry(key)
	}
	b, ok := r.operations[key]
	return b, ok
}

// MountUserProtocol binds a generated permission-protected wire adapter.
// The target must select the protocol by name. Its identity source cannot
// be changed to an API key or a service by the host. Only a selected
// protocol requires a concrete handler during Setup.
func (r *Registry) MountUserProtocol(name, pattern, permission string, h http.Handler) bool {
	r.guardWritable("MountUserProtocol")
	if !r.registeringModule || r.registered {
		panic("appkit: MountUserProtocol outside Register")
	}
	key := r.current + "." + name
	b, ok := r.selectedOperation(key)
	if !ok {
		return false
	}
	if r.httpRestrictions[r.current] == userQueries {
		r.RequireRuntime(fmt.Errorf("appkit: protocol %q is not a user query", key))
		return false
	}
	if b.Audience != "user" || permission == "" {
		r.RequireRuntime(fmt.Errorf("appkit: protocol %q requires a user binding and permission", key))
		return false
	}
	r.MountOperation(name, pattern, permission, h)
	return r.boundOperations[key]
}

// MountOperation registers only explicitly exposed operations. The host
// selects the identity source, never the business permission.
func (r *Registry) MountOperation(name, pattern, permission string, h http.Handler) {
	if _, bound := r.contractRoutes[r.current+"."+name]; bound {
		r.RequireRuntime(fmt.Errorf("appkit: %s requires a domain contract declaration", name))
		return
	}
	r.mountOperation(name, pattern, permission, h)
}

func (r *Registry) mountOperation(name, pattern, permission string, h http.Handler) {
	r.guardWritable("MountOperation")
	if !r.registeringModule || r.registered {
		panic("appkit: MountOperation outside Register")
	}
	key := r.current + "." + name
	b, ok := r.selectedOperation(key)
	if !ok {
		return
	}
	if r.boundOperations[key] || h == nil {
		if r.boundOperations[key] {
			r.inspectOps.issue(key, "operation_duplicate")
		}
		r.RequireRuntime(fmt.Errorf("invalid or repeated operation %q", key))
		return
	}
	if (permission == "") != (b.Audience == "public") {
		r.RequireRuntime(fmt.Errorf("operation %q audience conflicts with permission", key))
		return
	}
	mode := r.httpRestrictions[r.current]
	restricted := mode == userQueries || mode == userOperations
	if restricted {
		method, path, _ := strings.Cut(pattern, " ")
		ordinary := method == http.MethodGet || (mode == userOperations && (method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete))
		if b.Audience != "user" || b.Policy == "" || !strings.HasPrefix(path, "/") || !ordinary {
			r.RequireRuntime(fmt.Errorf("appkit: %q requires a session-bound user operation permitted by %s", key, mode))
			return
		}
	}
	r.boundOperations[key] = true
	before := len(r.mounts)
	switch b.Audience {
	case "user":
		if b.Policy != "" {
			next := h
			h = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				check := r.userSessions[b.Policy].verify
				if check == nil {
					apperr.WriteProblem(w, apperr.Unavailable(nil))
					return
				}
				snapshot := UserSessionRequest{
					Method: req.Method, Path: req.URL.Path, RemoteAddr: req.RemoteAddr,
					ForwardedFor: slices.Clone(req.Header.Values("X-Forwarded-For")),
					RealIP:       slices.Clone(req.Header.Values("X-Real-IP")),
				}
				if err := check(req.Context(), snapshot); err != nil {
					apperr.WriteProblem(w, err)
					return
				}
				next.ServeHTTP(w, req)
			})
		}
		if restricted {
			// Keep other mounts suppressed, including those made during Setup.
			r.appendMount("", pattern, r.Require(permission, h), routePermission, permission)
		} else {
			r.MountPermission(pattern, permission, h)
		}
	case "service":
		r.MountInternalService(pattern, b.bindActor(r.Require(permission, h)))
	case "api":
		r.MountAuthScheme(pattern, b.Scheme, b.Policy, b.bindActor(r.Require(permission, h)))
	case "public":
		r.MountPublic(pattern, r.publicPeers.bind(h))
	}
	if len(r.mounts) > before {
		r.mounts[before].operation = true
		r.mounts[before].authProvider = b.Provider
		if r.inspectOps != nil {
			r.inspectOps.entry(key).Bound = true
			if b.Audience == "api" {
				r.inspectOps.apiMounts[key] = r.mounts[before]
			}
		}
	}
}

func (a *App) validateOperations() error {
	r := a.reg
	// Headless startup without operation surfaces checks only actual
	// mounts. Inspection also reports selected but unreachable operations.
	if !a.cfg.httpEnabled && len(r.operationSurfaces) == 0 {
		return nil
	}
	for _, err := range a.operationFailures {
		return err
	}
	return nil
}

// Startup stops at the first failure in declaration order. Inspection uses
// the same checks, retaining every finding but none of the error text.
func (a *App) operationFailures(yield func(OperationIssue, error) bool) {
	r := a.reg
	for _, b := range a.cfg.operations {
		module, _, _ := strings.Cut(b.Operation, ".")
		if _, selected := r.operations[b.Operation]; !selected {
			continue
		}
		if !a.cfg.httpEnabled && r.operationSurfaces[module] == "" {
			if !yield(OperationIssue{Operation: b.Operation, Code: "surface_missing"}, fmt.Errorf("appkit: missing operation surface for %q", module)) {
				return
			}
		}
		if b.Audience == "user" && b.Policy != "" && r.userSessions[b.Policy].provider != b.Provider {
			code := "session_missing"
			if _, ok := r.userSessions[b.Policy]; ok {
				code = "session_provider_mismatch"
			}
			if !yield(OperationIssue{Operation: b.Operation, Code: code}, fmt.Errorf("appkit: operation %q has no user session policy %q", b.Operation, b.Policy)) {
				return
			}
		}
		if !r.boundOperations[b.Operation] {
			if !yield(OperationIssue{Operation: b.Operation, Code: "operation_unbound"}, fmt.Errorf("appkit: unbound HTTP operation %q", b.Operation)) {
				return
			}
		}
	}
}

type serviceOperationKey struct{}

// ServiceOperationFrom returns the verified service identity only while
// handling a generated service operation. A service credential accompanying
// a user request does not change its replay scope.
func ServiceOperationFrom(ctx context.Context) (ServicePrincipal, bool) {
	if active, _ := ctx.Value(serviceOperationKey{}).(bool); !active {
		return ServicePrincipal{}, false
	}
	return ServicePrincipalFrom(ctx)
}

// API authentication supplies its actor. A service operation gets a fresh
// actor from the verified recipient grant, scoped to this handler only.
func (b OperationBinding) bindActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := ActorFrom(r.Context())
		if ok && b.Audience == "api" {
			p, verified := AuthPrincipalFrom(r.Context())
			ok = verified && p.Scheme == b.Scheme && p.Policy == b.Policy && p.SubjectID != "" && p.SubjectID == actor.UserID && p.TenantID == actor.TenantID
		} else if b.Audience == "service" {
			p, verified := ServicePrincipalFrom(r.Context())
			ok = verified && (!ok || (p.Subject == actor.UserID && p.TenantID == actor.TenantID))
			if ok {
				ctx := context.WithValue(r.Context(), serviceOperationKey{}, true)
				r = r.WithContext(WithActor(ctx, Actor{UserID: p.Subject, TenantID: p.TenantID, Perms: p.OperationPermissions}))
			}
		}
		if !ok {
			apperr.WriteProblem(w, apperr.Unauthenticated("verified operation identity required"))
			return
		}
		next.ServeHTTP(w, r)
	})
}
