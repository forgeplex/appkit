package delegation

import (
	"context"
	"time"
)

type sourceKey struct{}
type callKey struct{}

type ReadScope struct {
	Restricted          bool
	PlatformPermissions []string
	Until               time.Time
}

type Grant struct {
	Scope       ReadScope
	Matches     func(context.Context) bool
	User        string
	Permissions []string
	Until       time.Time
}

type source func(context.Context, string, string) Grant

func BindRPC(ctx context.Context, authorize source) context.Context {
	return context.WithValue(ctx, sourceKey{}, authorize)
}

type receipt struct {
	Grant
	system, method string

	done, sourceDone <-chan struct{}
}

// ForCall runs on the original context but installs only the decision on the
// recipient. Firewall removes both keys on any subsequent hop.
func ForCall(from, to context.Context, system, method string) context.Context {
	authorize, _ := from.Value(sourceKey{}).(source)
	if authorize == nil || to.Done() == nil {
		return to
	}
	g := authorize(from, system, method)
	if g.Until.IsZero() && !g.Scope.Restricted && g.Scope.Until.IsZero() {
		return to
	}
	return context.WithValue(to, callKey{}, receipt{
		Grant: g, system: system, method: method, done: to.Done(), sourceDone: from.Done(),
	})
}

func CurrentRPC(ctx context.Context, system, method string) (Grant, bool) {
	r, ok := ctx.Value(callKey{}).(receipt)
	if !ok || r.system != system || r.method != method || r.Until.IsZero() || !r.Matches(ctx) ||
		ctx.Err() != nil || !time.Now().Before(r.Until) {
		return Grant{}, false
	}
	select {
	case <-r.sourceDone:
		return Grant{}, false
	case <-r.done:
		return Grant{}, false
	default:
		return r.Grant, true
	}
}

// RestrictRead prevents an ambient cross-tenant transaction flag from
// laundering narrow scope when no positive grant can cross the firewall.
func RestrictRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, callKey{}, receipt{Grant: Grant{Scope: ReadScope{Restricted: true}}})
}

// ReadConstraints preserves denials even when there is no positive service
// grant. An absent scope never authorizes cross-tenant access.
func ReadConstraints(ctx context.Context, system, method string) ReadScope {
	r, ok := ctx.Value(callKey{}).(receipt)
	if !ok {
		return ReadScope{}
	}
	deny := ReadScope{Restricted: true}
	if r.system != system || r.method != method || r.Matches == nil || !r.Matches(ctx) || ctx.Err() != nil ||
		(!r.Scope.Until.IsZero() && !time.Now().Before(r.Scope.Until)) {
		return deny
	}
	select {
	case <-r.sourceDone:
		return deny
	case <-r.done:
		return deny
	default:
		return r.Scope
	}
}

// SameRPC requires the original call receipt on both sides of the writer.
func SameRPC(caller, writer context.Context) bool {
	a, _ := caller.Value(callKey{}).(receipt)
	b, _ := writer.Value(callKey{}).(receipt)
	return a.done != nil && a.done == b.done
}
