package appkit

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

// ConfirmationRequest contains the original request target and body. The
// verifier must bind them to the current identity and tenant, consume the approval
// once, and return an error when the outcome is unknown.
type ConfirmationRequest struct {
	Operation, Method string
	ID, RequestURI    string `json:"-"`
	Body              []byte `json:"-"`
}

func (ConfirmationRequest) String() string       { return "[REDACTED]" }
func (ConfirmationRequest) GoString() string     { return "[REDACTED]" }
func (ConfirmationRequest) LogValue() slog.Value { return slog.StringValue("[REDACTED]") }

type confirmer struct {
	policy  string
	binding confirmationBinding
	verify  func(context.Context, ConfirmationRequest) error
}

// ConfirmCommands supplies the verifier for user commands within the current tenant.
// A fresh confirmation is required even when replaying an earlier response.
func ConfirmCommands(policy string, verify func(context.Context, ConfirmationRequest) error) Option {
	return func(c *appConfig) { c.confirmers = append(c.confirmers, confirmer{policy: policy, verify: verify}) }
}

// ConfirmPlatformCommands supplies a separate verifier for user commands on
// shared tables, a named tenant or an authorized batch of tenant writes.
// The caller must have no tenant, API or service identity.
func ConfirmPlatformCommands(policy string, verify func(context.Context, ConfirmationRequest) error) Option {
	return func(c *appConfig) {
		c.confirmers = append(c.confirmers, confirmer{policy: policy, binding: confirmationBinding{platform: true}, verify: verify})
	}
}

// ConfirmAPICommands registers a separate verifier for a confirmation policy
// on one API authentication scheme and route policy. The verifier must consume
// a request-specific approval bound to the verified principal and credential.
func ConfirmAPICommands(scheme, routePolicy, policy string, verify func(context.Context, ConfirmationRequest) error) Option {
	return func(c *appConfig) {
		c.confirmers = append(c.confirmers, confirmer{policy: policy, binding: confirmationBinding{api: true, scheme: scheme, route: routePolicy}, verify: verify})
	}
}

type confirmationBinding struct {
	api, platform bool
	scheme, route string
}

// A user approval never substitutes for API authentication or vice versa.
func (b confirmationBinding) credential(ctx context.Context, a Actor) (string, bool) {
	if b.platform {
		_, api := AuthPrincipalFrom(ctx)
		_, service := ServicePrincipalFrom(ctx)
		return "", !api && !service && a.TenantID == ""
	}
	if strings.TrimSpace(a.TenantID) == "" {
		return "", false
	}
	if !b.api {
		return "", true
	}
	p, ok := AuthPrincipalFrom(ctx)
	return p.CredentialID, ok && p.Scheme == b.scheme && p.Policy == b.route && p.SubjectID == a.UserID && p.TenantID == a.TenantID && strings.TrimSpace(p.CredentialID) != ""
}

// ConfirmationOrigin holds transport observations for audit records only.
// Host and UserAgent are client-controlled. RemoteAddr identifies the peer,
// which may be a proxy. These values must not be used for authorization.
type ConfirmationOrigin struct {
	RemoteAddr, Host, UserAgent string
}

func (ConfirmationOrigin) String() string       { return "[REDACTED]" }
func (ConfirmationOrigin) GoString() string     { return "[REDACTED]" }
func (ConfirmationOrigin) LogValue() slog.Value { return slog.StringValue("[REDACTED]") }

// ConfirmedOrigin returns a copy for the admitted operation and actor. It
// never exposes the underlying HTTP request, body or confirmation identifier.
func ConfirmedOrigin(ctx context.Context, operation string) (ConfirmationOrigin, bool) {
	proof := matchingConfirmation(ctx, operation)
	if proof == nil || !proof.used.Load() {
		return ConfirmationOrigin{}, false
	}
	return proof.origin, true
}

type confirmationKey struct{}
type confirmation struct {
	origin                              ConfirmationOrigin
	operation, user, tenant, credential string
	binding                             confirmationBinding
	used                                atomic.Bool
}

// CommandConfirmation is bound during registration. Generated handlers call it
// after validation and object authorization, before HTTP replay.
type CommandConfirmation struct {
	operation string
	binding   confirmationBinding
	verify    func(context.Context, ConfirmationRequest) error
}

// CommandConfirmation resolves the current module's exposed operation.
// The generator supplies the declared write scope ("tenant", "tenant-user" or "platform").
func (r *Registry) CommandConfirmation(name, policy, scope string) CommandConfirmation {
	r.guardWritable("CommandConfirmation")
	if !r.registeringModule || r.registered {
		panic("appkit: CommandConfirmation outside Register")
	}
	key := r.current + "." + name
	b, ok := r.selectedOperation(key)
	if r.inspectOps != nil {
		entry := r.inspectOps.entry(key)
		entry.Confirmation, entry.Scope = policy, scope
	}
	if mode := r.httpRestrictions[r.current]; !ok || mode == noHTTP || mode == userQueries {
		return CommandConfirmation{}
	}
	var binding confirmationBinding
	switch {
	case scope == "platform" && b.Audience == "user":
		binding.platform = true
	case (scope == "tenant" || scope == "tenant-user") && b.Audience == "user":
	case scope == "tenant" && b.Audience == "api":
		binding = confirmationBinding{api: true, scheme: b.Scheme, route: b.Policy}
	default:
		r.inspectOps.issue(key, "confirmation_mismatch")
		r.RequireRuntime(fmt.Errorf("appkit: %q requires a valid confirmation scope and audience", key))
		return CommandConfirmation{}
	}
	var selected *confirmer
	otherBinding := false
	for i, c := range r.confirmers {
		if c.policy != policy {
			continue
		}
		if c.binding != binding {
			otherBinding = true
			continue
		}
		if selected != nil {
			r.inspectOps.issue(key, "confirmation_duplicate")
			r.RequireRuntime(fmt.Errorf("appkit: duplicate confirmation for %q", key))
			return CommandConfirmation{}
		}
		selected = &r.confirmers[i]
	}
	if policy == "" || selected == nil || selected.verify == nil {
		code := "confirmation_missing"
		if policy != "" && selected == nil && otherBinding {
			code = "confirmation_mismatch"
		}
		r.inspectOps.issue(key, code)
		r.RequireRuntime(fmt.Errorf("appkit: %q requires a matching confirmation verifier for %q", key, policy))
		return CommandConfirmation{}
	}
	return CommandConfirmation{operation: key, binding: binding, verify: selected.verify}
}

// Confirm returns a single-use context for the generated Service invocation.
// The verifier gets a detached copy of the bytes used by the decoder.
func (c CommandConfirmation) Confirm(r *http.Request, body []byte) (context.Context, error) {
	ctx := r.Context()
	a, ok := ActorFrom(ctx)
	credential, valid := c.binding.credential(ctx, a)
	ids := r.Header.Values("X-Action-Auth-ID")
	if c.verify == nil || !valid || !ok || strings.TrimSpace(a.UserID) == "" || a.TenantID != callctx.From(ctx).TenantID || len(ids) != 1 || strings.TrimSpace(ids[0]) == "" || strings.Contains(ids[0], ",") {
		return nil, apperr.PermissionDenied("command confirmation required")
	}
	req := ConfirmationRequest{Operation: c.operation, ID: strings.TrimSpace(ids[0]), Method: r.Method, RequestURI: r.URL.RequestURI(), Body: append([]byte(nil), body...)}
	if err := c.verify(ctx, req); err != nil {
		return nil, err
	}
	return context.WithValue(ctx, confirmationKey{}, &confirmation{origin: ConfirmationOrigin{RemoteAddr: r.RemoteAddr, Host: r.Host, UserAgent: r.UserAgent()}, operation: c.operation, user: a.UserID, tenant: a.TenantID, binding: c.binding, credential: credential}), nil
}

// ConsumeConfirmation admits exactly one matching Service call. This local
// marker is never transported as caller-supplied identity or event metadata.
func ConsumeConfirmation(ctx context.Context, operation string) error {
	proof := matchingConfirmation(ctx, operation)
	if proof == nil || !proof.used.CompareAndSwap(false, true) {
		return apperr.PermissionDenied("confirmed command required")
	}
	return nil
}

func matchingConfirmation(ctx context.Context, operation string) *confirmation {
	proof, _ := ctx.Value(confirmationKey{}).(*confirmation)
	a, ok := ActorFrom(ctx)
	if proof == nil || !ok || proof.operation != operation || proof.user != a.UserID || proof.tenant != a.TenantID || proof.tenant != callctx.From(ctx).TenantID {
		return nil
	}
	credential, valid := proof.binding.credential(ctx, a)
	if !valid || credential != proof.credential {
		return nil
	}
	return proof
}
