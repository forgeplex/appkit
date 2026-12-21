package appkit

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

type handshakeKey struct{}
type handshakePermit struct {
	operation, user, tenant string
	spent                   atomic.Bool
}

// MountHandshake binds a generated challenge exchange to a live user session.
// A successful session check admits only the matching use case, once.
func (r *Registry) MountHandshake(name, pattern, permission string, h http.Handler) {
	r.guardWritable("MountHandshake")
	if !r.registeringModule || r.registered {
		panic("appkit: MountHandshake outside Register")
	}
	key := r.current + "." + name
	b, ok := r.selectedOperation(key)
	if !ok {
		return
	}
	if b.Audience != "user" || b.Policy == "" || b.Provider == "" || permission == "" || h == nil || !strings.HasPrefix(pattern, "POST /") || !strings.HasSuffix(pattern, "/handshake") {
		r.RequireRuntime(fmt.Errorf("appkit: handshake %q requires POST, permission and live user session", key))
		return
	}
	r.MountOperation(name, pattern, permission, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		a, ok := ActorFrom(req.Context())
		if !ok || strings.TrimSpace(a.UserID) == "" {
			apperr.WriteProblem(w, apperr.PermissionDenied("user required"))
			return
		}
		permit := &handshakePermit{operation: key, user: a.UserID, tenant: a.TenantID}
		defer permit.spent.Store(true)
		h.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), handshakeKey{}, permit)))
	}))
}

// ConsumeHandshake admits the generated session step. It grants no approval
// for the subsequent business command, which must verify its own confirmation.
func ConsumeHandshake(ctx context.Context, operation string) error {
	permit, _ := ctx.Value(handshakeKey{}).(*handshakePermit)
	a, ok := ActorFrom(ctx)
	_, api := AuthPrincipalFrom(ctx)
	_, svc := ServicePrincipalFrom(ctx)
	if permit == nil || !ok || api || svc || permit.operation != operation || permit.user != a.UserID || permit.tenant != a.TenantID || permit.tenant != callctx.From(ctx).TenantID || !permit.spent.CompareAndSwap(false, true) {
		return apperr.PermissionDenied("live user session required")
	}
	return nil
}
