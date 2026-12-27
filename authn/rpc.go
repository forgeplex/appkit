package authn

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
	"github.com/forgeplex/appkit/internal/delegation"
)

const rpcTTL = 10 * time.Second

// RPCDelegation attests a single operation, never a set of caller-supplied
// permissions. The recipient assigns its own permission after verification.
type RPCDelegation struct {
	Recipient    string `json:"recipient"`
	System       string `json:"system"`
	Method       string `json:"method"`
	Object       string `json:"object,omitempty"`
	Purpose      string `json:"purpose"`
	User         string `json:"user,omitempty"`
	Organization string `json:"org,omitempty"`
	Issued       int64  `json:"issued,omitempty"`
	Expires      int64  `json:"expires,omitempty"`
	Digest       string `json:"digest"`
}

// RPCPolicy must check the issuer, subject, destination, path and exact
// operation. A user grant needs a domain permission. A job grant has none.
type RPCPolicy func(context.Context, appkit.ServicePrincipal, RPCDelegation, string, []byte) (string, error)

func (d RPCDelegation) valid(p appkit.ServicePrincipal) bool {
	if p.TenantID != "" || p.MerchantID != "" || !serviceIdentifier(d.Recipient) || !serviceIdentifier(d.Purpose) || appkit.RPCPermission(d.System, d.Method) == "" || len(d.Digest) != 64 || p.ExpiresAt.Sub(p.IssuedAt) > rpcTTL || !time.Now().Before(p.ExpiresAt) {
		return false
	}
	if d.User == "" {
		return d.Organization == "" && d.Issued == 0 && d.Expires == 0
	}
	return serviceIdentifier(d.User) && d.User != p.Subject && (d.Organization == "" || serviceIdentifier(d.Organization)) && d.Issued > 0 && d.Issued <= p.IssuedAt.Unix() && d.Expires >= p.ExpiresAt.Unix()
}

// RPCBinding pairs a private operation adapter with its own outbound client.
// Do not expose the binding to generic clients. No credential is cached for a
// delegated request, including retries. An ordinary call keeps its old policy.
type RPCBinding struct{ transport contract.RequestBinding }

func (b *RPCBinding) Provider(p *CachingServiceCredentialProvider) contract.ServiceCredentialProvider {
	return b.transport.Provider(p)
}
func (b *RPCBinding) Bind(ctx context.Context, d RPCDelegation) context.Context {
	return b.transport.Bind(ctx, d.System, d.Method, func(base contract.ServiceCredentialProvider, c context.Context, s contract.ServiceScope, sum string) (contract.ServiceCredential, error) {
		p, ok := base.(*CachingServiceCredentialProvider)
		if !ok || p == nil || s.TenantID != "" {
			return contract.ServiceCredential{}, apperr.PermissionDenied("invalid delegation")
		}
		claim := d
		claim.Digest = sum
		raw, expiry, err := p.signer.sign(c, s.Audience, ServiceDelegation{}, &claim)
		return contract.ServiceCredential{Token: raw, ExpiresAt: expiry}, err
	})
}

func (v *ServiceVerifier) bindRPC(r *http.Request, p appkit.ServicePrincipal, d RPCDelegation, m callctx.Meta) (context.Context, error) {
	ctx := r.Context()
	denied := apperr.PermissionDenied("invalid RPC binding")
	_, actor := appkit.ActorFrom(ctx)
	_, api := appkit.AuthPrincipalFrom(ctx)
	_, prior := appkit.ServicePrincipalFrom(ctx)
	if actor || api || prior || len(headerValues(r.Header, "Authorization")) != 0 || r.Method != http.MethodPost || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.Body == nil {
		return nil, denied
	}
	var body bytes.Buffer
	sum, err := contract.RequestDigest(r.Method, r.URL.Path, io.TeeReader(r.Body, &body))
	if err != nil || sum != d.Digest {
		return nil, denied
	}
	r.Body = io.NopCloser(&body)
	perm, err := v.rpc(ctx, p, d, r.URL.Path, bytes.Clone(body.Bytes()))
	if err != nil {
		return nil, err
	}
	if d.User == "" && perm != "" || d.User != "" && !strings.HasPrefix(perm, d.System+":") {
		return nil, denied
	}
	// Neither actor nor general operation permissions are installed. The grant
	// is available only through the generated method's ordinary contract.Call.
	ctx = callctx.With(appkit.WithServicePrincipal(ctx, p), m)
	return delegation.BindRPC(ctx, func(src context.Context, system, method string) delegation.Grant {
		_, hasActor := appkit.ActorFrom(src)
		_, hasAPI := appkit.AuthPrincipalFrom(src)
		sp, ok := appkit.ServicePrincipalFrom(src)
		if hasActor || hasAPI || !ok || sp.Subject != p.Subject || sp.Issuer != p.Issuer || sp.TenantID != "" || sp.MerchantID != "" || callctx.From(src) != m || system != d.System || method != d.Method {
			return delegation.Grant{Scope: delegation.ReadScope{Restricted: true}}
		}
		return delegation.Grant{User: d.User, Permissions: []string{perm}, Until: p.ExpiresAt, Scope: delegation.ReadScope{Until: p.ExpiresAt}, Matches: func(c context.Context) bool { return callctx.From(c) == m }}
	}), nil
}

type verifiedSubjectKey struct{}

// VerifiedOperator checks the original OIDC snapshot even after a managed
// platform projection removed the tenant. Never exposes the subject token.
func VerifiedOperator(ctx context.Context, org string, required ...string) bool {
	v, ok := ctx.Value(verifiedSubjectKey{}).(verifiedUser)
	a, present := appkit.ActorFrom(ctx)
	exp, valid := appkit.IdentityExpiryFrom(ctx)
	_, service := appkit.ServicePrincipalFrom(ctx)
	_, api := appkit.AuthPrincipalFrom(ctx)
	if !ok || !present || !valid || service || api || org == "" || v.actor.TenantID != org || a.UserID == "" || v.actor.UserID != a.UserID ||
		a.TenantID != "" && a.TenantID != org || a.TenantID != callctx.From(ctx).TenantID || a.IssuedAt.IsZero() || !v.actor.IssuedAt.Equal(a.IssuedAt) || !v.expiry.Equal(exp) || !time.Now().Before(exp) || ctx.Err() != nil {
		return false
	}
	for _, code := range required {
		if code == "" || !slices.Contains(v.actor.Perms, code) || !slices.Contains(a.Perms, code) {
			return false
		}
	}
	return len(required) > 0
}

// BindPlatformRead pairs a trusted ingress decision with exactly one local or
// remote method. Call only after authenticating an external principal and
// authorizing the operation. The local permission is never serialized.
func (b *RPCBinding) BindPlatformRead(ctx context.Context, d RPCDelegation, permission string) (context.Context, error) {
	m := callctx.From(ctx)
	until := time.Unix(d.Expires, 0)
	valid := func(c context.Context) bool {
		_, actor := appkit.ActorFrom(c)
		_, service := appkit.ServicePrincipalFrom(c)
		_, api := appkit.AuthPrincipalFrom(c)
		return !actor && !service && !api && m.TenantID == "" && m == callctx.From(c) && c.Err() == nil
	}
	if !valid(ctx) || !strings.HasSuffix(permission, ":read_all") || !serviceIdentifier(d.User) || !serviceIdentifier(d.Purpose) || !serviceIdentifier(d.Recipient) || appkit.RPCPermission(d.System, d.Method) == "" || !strings.HasPrefix(permission, d.System+":") || d.Issued <= 0 || d.Issued > time.Now().Unix() || !time.Now().Before(until) {
		return nil, apperr.PermissionDenied("invalid method delegation")
	}
	ctx = delegation.BindRPC(ctx, func(src context.Context, system, method string) delegation.Grant {
		if !valid(src) || system != d.System || method != d.Method {
			return delegation.Grant{Scope: delegation.ReadScope{Restricted: true}}
		}
		// This ingress is a local platform reader, never a delegated service or reviewer.
		return delegation.Grant{Scope: delegation.ReadScope{Until: until, PlatformPermissions: []string{permission}}, Matches: func(c context.Context) bool { return callctx.From(c) == m }}
	})
	return b.Bind(ctx, d), nil
}
