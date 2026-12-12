package idem

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

// Operation binds replay to the current identity and all decoded input fields.
// Generated code invokes it after bounded field decoding and route and object
// authorization. The handler uses those fields and receives no second body.
// Domain uniqueness constraints still protect effects across a post-commit crash.
func Operation(store *Store, log *slog.Logger) func(http.ResponseWriter, *http.Request, map[string]string, http.Handler) {
	scope := WithKeyScope(func(r *http.Request, key string) (string, error) {
		actor, ok := appkit.ActorFrom(r.Context())
		if !ok || actor.UserID == "" {
			return "", apperr.Unauthenticated("authentication required")
		}
		if len(r.Header.Values(HeaderKey)) != 1 || len(key) > 256 || strings.TrimSpace(key) != key {
			return "", errKeyPartInvalid
		}
		data, err := json.Marshal([3]string{actor.UserID, actor.TenantID, callctx.From(r.Context()).TenantID})
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		return "json-" + hex.EncodeToString(sum[:]), nil
	})
	return func(w http.ResponseWriter, r *http.Request, values map[string]string, next http.Handler) {
		// The re-encoded fingerprint can exceed the wire limit because it
		// includes path and query fields and escapes JSON strings. Keep the
		// same fingerprint without treating it as a second request body.
		canonical := WithCanonicalizer(func(*http.Request, []byte) ([]byte, error) {
			return json.Marshal(values)
		})
		clone := r.WithContext(r.Context())
		clone.Body, clone.GetBody, clone.ContentLength = http.NoBody, nil, 0
		Middleware(store, log, WithRequired(), scope, canonical)(next).ServeHTTP(w, clone)
	}
}
