package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/internal/httpbinding"
)

// Admission decides whether the authenticated HTTP chain may continue.
// Public requests may have no actor. An error stops dispatch. Admission
// never receives the writer, a continuation or a mutable request context.
type Admission func(context.Context, AdmissionRequest) (Permit, error)

// Permit carries response metadata for an admission decision.
// RetryAfterSeconds is emitted only on rejection.
type Permit struct {
	RetryAfterSeconds int
}

// AdmissionRequest exposes a snapshot of routing information. ReadBody is
// optional, synchronous and single-use. It returns an isolated copy of at
// most limit bytes. Failure stops dispatch even if the caller ignores it.
type AdmissionRequest struct {
	// Header returns one untrusted custom X- header during the check.
	// Reserved identity headers and ambiguous or absent values return "".
	Header   func(string) string
	Method   string
	URL      url.URL
	ReadBody func(limit int64) ([]byte, error)
	// OnRelease must be called synchronously immediately after acquisition.
	// Registered callbacks run in reverse order on return, rejection or panic
	// in either admission or the downstream handler. A late registration
	// releases immediately. The caller owns resources until registration.
	OnRelease func(func())
}

// RejectJSON returns a terminal admission error for protocols with their own
// rejection envelope. Supply only client-safe JSON and a 4xx or 5xx status.
// Invalid responses fail closed using the standard internal error.
func RejectJSON(status int, body []byte) error {
	if status < 400 || status > 599 || !json.Valid(body) {
		return errors.New("invalid admission rejection")
	}
	return &jsonRejection{status, bytes.Clone(body)}
}

type jsonRejection struct {
	status int
	body   []byte
}

func (*jsonRejection) Error() string { return "admission rejected" }

// Admit is bound by bootstrap after identity verification. Tests can exercise
// the same chain without opening a listener.
func Admit(log *slog.Logger, check Admission) func(http.Handler) http.Handler {
	if check == nil {
		panic("httpserver: missing admission check")
	}
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var releases []func()
			defer func() {
				for _, release := range releases {
					defer release()
				}
			}()
			permit, err := evaluateAdmission(w, r, check, &releases)
			if err != nil {
				if permit.RetryAfterSeconds > 0 {
					w.Header().Set("Retry-After", strconv.Itoa(permit.RetryAfterSeconds))
				}
				if rejection, ok := err.(*jsonRejection); ok {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(rejection.status)
					_, _ = w.Write(rejection.body)
					return
				}
				WriteError(log, w, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func evaluateAdmission(w http.ResponseWriter, r *http.Request, check Admission, releases *[]func()) (permit Permit, err error) {
	var mu sync.Mutex
	var readErr error
	var used, closed bool
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		closed = true
		if _, rejected := err.(*jsonRejection); readErr != nil && !rejected {
			err = readErr
		}
	}()
	register := func(release func()) {
		if release == nil {
			return
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			release()
			return
		}
		*releases = append(*releases, release)
		mu.Unlock()
	}
	read := func(limit int64) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return nil, errors.New("admission completed")
		}
		if readErr != nil {
			return nil, readErr
		}
		if limit <= 0 || used {
			readErr = errors.New("admission requires a single positive body limit")
			return nil, readErr
		}
		used = true
		if r.Body == nil {
			return nil, nil
		}
		data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if e != nil {
			var large *http.MaxBytesError
			if errors.As(e, &large) {
				readErr = apperr.New("INVALID_ARGUMENT", http.StatusRequestEntityTooLarge, "request body too large")
			} else {
				readErr = apperr.New("INVALID_ARGUMENT", http.StatusBadRequest, "invalid request body")
			}
			return nil, readErr
		}
		// Keep transport ownership and Close semantics, including on rejection.
		r.Body = struct {
			io.Reader
			io.Closer
		}{bytes.NewReader(data), r.Body}
		return bytes.Clone(data), nil
	}
	header := func(name string) string {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return ""
		}
		key := http.CanonicalHeaderKey(name)
		if !strings.HasPrefix(key, "X-") || strings.HasPrefix(key, "X-Actor-") {
			return ""
		}
		switch key {
		case "X-Step-Up", "X-Service-Authorization", "X-Tenant-Id", "X-Caller", "X-Merchant-Id":
			return ""
		}
		if values := r.Header.Values(key); len(values) == 1 {
			return values[0]
		}
		return ""
	}
	ctx := r.Context()
	if actor, ok := appkit.ActorFrom(ctx); ok {
		actor.Perms = slices.Clone(actor.Perms)
		ctx = appkit.WithActor(ctx, actor)
	}
	return check(ctx, AdmissionRequest{Header: header, Method: r.Method, URL: *r.URL, ReadBody: read, OnRelease: register})
}

// ActionMiddleware is used by generated route bindings. Request handling,
// input isolation, rejection and release all use the target admission path.
func ActionMiddleware(log *slog.Logger, checks ...Admission) appkit.ActionChain {
	steps := make([]func(http.Handler) http.Handler, len(checks))
	for i, check := range checks {
		steps[i] = Admit(log, check)
	}
	return httpbinding.NewChain(steps)
}
