package contract

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

// RequestBinding selects a per-call credential only for the paired secure
// transport. Keep the instance private to the composition root. Credentials
// and proof material never enter the wire context or another contract hop.
type RequestBinding struct{ _ byte }
type boundProvider struct {
	ServiceCredentialProvider
	owner *RequestBinding
}
type credentialKey struct{}
type outgoingKey struct{}
type requestGrant struct {
	owner          *RequestBinding
	system, method string
	meta           callctx.Meta
	issue          func(ServiceCredentialProvider, context.Context, ServiceScope, string) (ServiceCredential, error)
}

func (b *RequestBinding) Provider(base ServiceCredentialProvider) ServiceCredentialProvider {
	return &boundProvider{base, b}
}

// Bind authorizes the next matching generated RPC to mint a fresh credential
// per HTTP attempt. The callback receives only the firewalled scope and digest.
func (b *RequestBinding) Bind(ctx context.Context, system, method string, issue func(ServiceCredentialProvider, context.Context, ServiceScope, string) (ServiceCredential, error)) context.Context {
	return context.WithValue(ctx, credentialKey{}, requestGrant{b, system, method, callctx.From(ctx), issue})
}
func forTransport(from, to context.Context, system, method string) context.Context {
	g, ok := from.Value(credentialKey{}).(requestGrant)
	if !ok || g.owner == nil || g.system != system || g.method != method || g.meta != callctx.From(to) || g.issue == nil {
		return to
	}
	return context.WithValue(to, outgoingKey{}, g)
}
func (t *serviceTransport) credential(req *http.Request, ctx context.Context, scope ServiceScope) (ServiceCredential, error) {
	g, ok := req.Context().Value(outgoingKey{}).(requestGrant)
	if !ok {
		return t.provider.ServiceCredential(ctx, scope)
	}
	provider, ok := t.provider.(*boundProvider)
	if !ok || provider.owner != g.owner || g.meta != callctx.From(ctx) || req.GetBody == nil || req.URL.RawQuery != "" || req.URL.RawPath != "" {
		return ServiceCredential{}, apperr.PermissionDenied("request delegation mismatch")
	}
	body, err := req.GetBody()
	if err != nil {
		return ServiceCredential{}, err
	}
	defer body.Close()
	sum, err := RequestDigest(req.Method, req.URL.Path, body)
	if err != nil {
		return ServiceCredential{}, err
	}
	return g.issue(provider.ServiceCredentialProvider, ctx, scope, sum)
}

// RequestDigest binds a small unary request to its exact route and wire body.
func RequestDigest(method, path string, body io.Reader) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n", method, path)
	const limit = 64 << 10
	n, err := io.Copy(h, io.LimitReader(body, limit+1))
	if err != nil || n > limit {
		return "", apperr.PermissionDenied("invalid bound request")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
