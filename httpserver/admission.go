package httpserver

import (
	"bytes"
	"context"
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
// Request capabilities are valid only until the check returns.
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
	// Pattern is the selected route template. It is empty before routing.
	Pattern string
	// RemoteAddr is the transport peer. Accept is the untrusted media preference.
	RemoteAddr string
	Accept     string

	step *admissionStep
}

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
			s := &admissionStep{request: r}
			defer s.release()
			permit, err := s.evaluate(w, check)
			original := r
			r = s.apply(w, r, err == nil)
			if original != r {
				// WithContext isolates application state. Pass only the matched
				// route back through nested checks for upstream instrumentation.
				defer func() { original.Pattern = r.Pattern }()
			}
			dispatch := next
			if err != nil {
				dispatch = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if permit.RetryAfterSeconds > 0 {
						w.Header().Set("Retry-After", strconv.Itoa(permit.RetryAfterSeconds))
					}
					if rejection, ok := err.(*admissionRejection); ok {
						rejection.write(w)
						return
					}
					WriteError(log, w, err)
				})
			}
			if s.after != nil {
				ctx := admissionContext(r.Context())
				dispatch = ObserveResponse(func(_ context.Context, e Response) {
					s.after(ctx, e)
				})(dispatch)
			}
			dispatch.ServeHTTP(w, r)
		})
	}
}

// Isolate the only mutable field in the user identity. ServicePrincipalFrom
// and AuthPrincipalFrom already copy their slice fields.
func admissionContext(ctx context.Context) context.Context {
	if actor, ok := appkit.ActorFrom(ctx); ok {
		actor.Perms = slices.Clone(actor.Perms)
		ctx = appkit.WithActor(ctx, actor)
	}
	return ctx
}

// The request is cleared under the lock before dispatch. Escaped callbacks
// cannot touch a live handler's body, response, or context.
type admissionStep struct {
	mu       sync.Mutex
	request  *http.Request
	releases []func()
	bound    context.Context
	headers  http.Header
	after    func(context.Context, Response)
	invalid  error
}

func (s *admissionStep) release() {
	for _, release := range s.releases {
		defer release()
	}
}

func (s *admissionStep) register(release func()) {
	if release == nil {
		return
	}
	s.mu.Lock()
	if s.request == nil {
		s.mu.Unlock()
		release()
		return
	}
	s.releases = append(s.releases, release)
	s.mu.Unlock()
}

func (s *admissionStep) evaluate(w http.ResponseWriter, check Admission) (permit Permit, err error) {
	var readErr error
	var used bool
	r := s.request
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.request = nil
		if s.invalid != nil {
			permit, err = Permit{}, s.invalid
			return
		}
		if _, rejected := err.(*admissionRejection); readErr != nil && !rejected {
			err = readErr
		}
	}()
	read := func(limit int64) ([]byte, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.request == nil {
			return nil, errAdmissionCompleted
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
	u := *r.URL
	if u.User != nil {
		user := *u.User
		u.User = &user
	}
	in := AdmissionRequest{
		Method: r.Method, URL: u, Pattern: r.Pattern, RemoteAddr: r.RemoteAddr,
		Accept: r.Header.Get("Accept"), ReadBody: read, OnRelease: s.register, step: s,
	}
	headerValues := in.HeaderValues
	in.Header = func(name string) string {
		if values := headerValues(name); len(values) == 1 {
			return values[0]
		}
		return ""
	}
	return check(admissionContext(r.Context()), in)
}

// HeaderValues returns an isolated copy of all matching custom X- header
// fields, including repeated proxy hops. The same exclusions apply as Header.
func (in AdmissionRequest) HeaderValues(name string) []string {
	s := in.step
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := http.CanonicalHeaderKey(name)
	if s.request == nil || !strings.HasPrefix(key, "X-") || strings.HasPrefix(key, "X-Actor-") {
		return nil
	}
	switch key {
	case "X-Step-Up", "X-Service-Authorization", "X-Tenant-Id", "X-Caller", "X-Merchant-Id":
		return nil
	}
	return slices.Clone(s.request.Header.Values(key))
}

// PathValue reads a matched route variable. Synthetic principal bindings
// belong to the generated decoder; use the verified context for identity.
func (in AdmissionRequest) PathValue(name string) string {
	s := in.step
	if s == nil || strings.HasPrefix(name, "@") {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.request == nil {
		return ""
	}
	return s.request.PathValue(name)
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
