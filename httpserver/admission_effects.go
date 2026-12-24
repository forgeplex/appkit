package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/httpbinding"
)

var errAdmissionCompleted = errors.New("admission completed")

// Stage changes until the check returns. Invalid instructions stop dispatch
// even if the caller ignores their errors. Never accept a replacement context.
func (s *admissionStep) change(fn func() error) error {
	if s == nil {
		return errAdmissionCompleted
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.request == nil {
		return errAdmissionCompleted
	}
	if s.invalid == nil {
		s.invalid = fn()
	}
	return s.invalid
}

func (s *admissionStep) context() context.Context {
	if s.bound != nil {
		return s.bound
	}
	return s.request.Context()
}

// AdmissionKey binds an immutable, request-local business value on success.
// Keep the key private to the adapter. Use a distinct variable per value.
// Keys cannot overwrite framework identities or cross a contract boundary.
type AdmissionKey[T any] struct{ _ byte }

type admissionKey[T any] struct{ owner *AdmissionKey[T] }

// Set stages a value for later checks and the handler. A key can be bound
// only once on the same request. Mutable values remain the owner's responsibility.
func (k *AdmissionKey[T]) Set(in AdmissionRequest, value T) error {
	s := in.step
	return s.change(func() error {
		ctx := s.context()
		key := admissionKey[T]{k}
		if k == nil || ctx.Value(key) != nil {
			return errors.New("invalid or repeated admission key")
		}
		// A closure prevents formatting the context from printing the value.
		s.bound = context.WithValue(ctx, key, func() T { return value })
		return nil
	})
}

// From returns the value bound by this key, if any.
func (k *AdmissionKey[T]) From(ctx context.Context) (T, bool) {
	if k != nil && ctx != nil {
		if get, ok := ctx.Value(admissionKey[T]{k}).(func() T); ok {
			return get(), true
		}
	}
	var zero T
	return zero, false
}

func (s *admissionStep) setHeader(key, value string) {
	if s.headers == nil {
		s.headers = make(http.Header)
	}
	s.headers.Set(key, value)
}

// Values require approval. A request ID and response metadata also apply to
// a deliberate rejection, so error reporting and observers agree with the wire.
func (s *admissionStep) apply(w http.ResponseWriter, r *http.Request, approved bool) *http.Request {
	if s.invalid != nil {
		return r
	}
	for name, values := range s.headers {
		w.Header().Set(name, values[0])
	}
	if approved && s.bound != nil {
		r = r.WithContext(s.bound)
	}
	if id := s.headers.Get(headerRequestID); id != "" && RequestIDFrom(r.Context()) != id {
		r = r.WithContext(callctx.Merge(r.Context(), callctx.Meta{RequestID: id}))
	}
	return r
}

// RequestID reuses the current correlation ID or, on an embedded host without
// Base, obtains it exactly once. It is echoed on admission and rejection.
// Neither the ID nor request headers convey authority.
func (in AdmissionRequest) RequestID() string {
	s := in.step
	var id string
	_ = s.change(func() error {
		id = s.headers.Get(headerRequestID)
		if id == "" {
			id = strings.TrimSpace(RequestIDFrom(s.request.Context()))
			if id == "" {
				id = strings.TrimSpace(s.request.Header.Get(headerRequestID))
			}
			id = ensureRequestID(id)
			s.setHeader(headerRequestID, id)
		}
		return nil
	})
	return id
}

// SetResponseHeader sets a custom X- field or Cache-Control: no-store before
// dispatch or rejection. Framing, identity and proxy headers are reserved.
func (in AdmissionRequest) SetResponseHeader(name, value string) error {
	s := in.step
	return s.change(func() error {
		key, err := httpbinding.ResponseHeader(name, value, false)
		if err != nil || !(strings.HasPrefix(key, "X-") || key == "Cache-Control" && value == "no-store") {
			return errors.New("invalid admission response header")
		}
		s.setHeader(key, value)
		return nil
	})
}

// AfterResponse registers one observer for this step. A completed rejection
// is also a response. Observers run from the innermost step out, each before
// its own OnRelease callbacks. Use OnRelease for cleanup on panic or hijack.
func (in AdmissionRequest) AfterResponse(observe func(context.Context, Response)) error {
	s := in.step
	return s.change(func() error {
		if observe == nil || s.after != nil {
			return errors.New("invalid or repeated admission observer")
		}
		s.after = observe
		return nil
	})
}

// RejectJSON returns a terminal admission error for protocols with their own
// rejection envelope. Supply only client-safe JSON and a 4xx or 5xx status.
// Invalid responses fail closed using the standard internal error.
func RejectJSON(status int, body []byte) error {
	return RejectResponse(status, http.Header{"Content-Type": {"application/json"}}, body)
}

// RejectResponse preserves a host's already rendered 4xx or 5xx response.
// The host is responsible for escaping HTML and excluding private details.
// Only a single content type and restrictive cache/security headers are accepted.
func RejectResponse(status int, header http.Header, body []byte) error {
	invalid := errors.New("invalid admission rejection")
	if status < 400 || status > 599 || !utf8.Valid(body) {
		return invalid
	}
	h := make(http.Header)
	for name, values := range header {
		key := http.CanonicalHeaderKey(name)
		if len(values) != 1 || h[key] != nil {
			return invalid
		}
		v := values[0]
		switch key {
		case "Content-Type":
			switch v {
			case "application/json", "application/json; charset=utf-8", "application/problem+json":
				if !json.Valid(body) {
					return invalid
				}
			case "text/plain; charset=utf-8", "text/html; charset=utf-8":
			default:
				return invalid
			}
		case "Cache-Control":
			if v != "no-store" {
				return invalid
			}
		case "Pragma":
			if v != "no-cache" {
				return invalid
			}
		case "Content-Security-Policy":
			if strings.TrimSpace(v) == "" || !utf8.ValidString(v) || strings.IndexFunc(v, unicode.IsControl) >= 0 {
				return invalid
			}
		default:
			return invalid
		}
		h.Set(key, v)
	}
	if h.Get("Content-Type") == "" {
		return invalid
	}
	return &admissionRejection{status, h, bytes.Clone(body)}
}

type admissionRejection struct {
	status int
	header http.Header
	body   []byte
}

func (*admissionRejection) Error() string { return "admission rejected" }

func (r *admissionRejection) write(w http.ResponseWriter) {
	for key, values := range r.header {
		if key == "Content-Security-Policy" {
			// SecurityHeaders lets HTML pages supply their own policy, e.g.
			// to allow a specific style hash. Keep custom outer policies.
			prior := w.Header().Values(key)
			if len(prior) != 1 || prior[0] != DefaultContentSecurityPolicy || r.header.Get("Content-Type") != "text/html; charset=utf-8" {
				w.Header().Add(key, values[0])
				continue
			}
		}
		w.Header().Set(key, values[0])
	}
	w.WriteHeader(r.status)
	_, _ = w.Write(r.body)
}
