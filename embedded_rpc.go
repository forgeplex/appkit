package appkit

import (
	"errors"
	"net/http"
)

// EmbeddedRPC is the internal service surface of an embedding host.
// Share one target across selected domain modules. Register all modules
// before serving. The host owns the listener and the verifier.
type EmbeddedRPC struct {
	routes  http.ServeMux
	handler http.Handler
}

// NewEmbeddedRPC applies the same identity boundary as a strict surface.
// Only credentials verified after clearing inbound identity can grant access.
func NewEmbeddedRPC(verify func(http.Handler) http.Handler) (*EmbeddedRPC, error) {
	if verify == nil {
		return nil, errors.New("embedded RPC requires service verification")
	}
	target := new(EmbeddedRPC)
	verified := verify(requireService(&target.routes))
	if verified == nil {
		return nil, errors.New("embedded RPC verifier returned no handler")
	}
	target.handler = identityBoundary(verified)
	return target, nil
}

// MountInternalService is called by generated domain registration only.
func (s *EmbeddedRPC) MountInternalService(pattern string, handler http.Handler) {
	s.routes.Handle(pattern, handler)
}

func (s *EmbeddedRPC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.handler == nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	s.handler.ServeHTTP(w, r)
}
