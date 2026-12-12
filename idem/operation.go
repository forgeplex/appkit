package idem

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

// Operation binds replay to the current identity and all decoded input fields.
// Generated code invokes it only after route and object authorization. Domain
// uniqueness constraints still protect effects across a post-commit crash.
func Operation(store *Store, log *slog.Logger) func(http.ResponseWriter, *http.Request, map[string]string, http.Handler) {
	protect := Middleware(store, log, WithRequired(), WithKeyScope(func(r *http.Request, key string) (string, error) {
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
	}))
	return func(w http.ResponseWriter, r *http.Request, values map[string]string, next http.Handler) {
		canonical, err := json.Marshal(values)
		if err != nil {
			apperr.WriteProblem(w, apperr.From(err))
			return
		}
		// The request's original body has already been bounded and decoded.
		clone := r.WithContext(r.Context())
		clone.Body = io.NopCloser(bytes.NewReader(canonical))
		clone.ContentLength = int64(len(canonical))
		protect(next).ServeHTTP(w, clone)
	}
}
