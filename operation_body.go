package appkit

import (
	"bytes"
	"github.com/forgeplex/appkit/apperr"
	"io"
	"net/http"
)

const operationBodyLimit = 1 << 20

// Before the API provider reads the signed body, bound it and make a fresh
// reader available to the generated decoder. No JSON normalization occurs here.
func boundedOperation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.URL.RawQuery) > 8192 || r.ContentLength > operationBodyLimit {
			apperr.WriteProblem(w, apperr.New(apperr.CodeInvalidArgument, 413, "operation request too large"))
			return
		}
		var raw []byte
		if r.Body != nil {
			var err error
			raw, err = io.ReadAll(io.LimitReader(r.Body, operationBodyLimit+1))
			if err != nil {
				apperr.WriteProblem(w, apperr.InvalidArgument("unreadable operation request"))
				return
			}
			if len(raw) > operationBodyLimit {
				apperr.WriteProblem(w, apperr.New(apperr.CodeInvalidArgument, 413, "operation request too large"))
				return
			}
		}
		clone := r.WithContext(r.Context())
		clone.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
		clone.Body, _ = clone.GetBody()
		next.ServeHTTP(w, clone)
	})
}

func verifiedBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.GetBody == nil {
			apperr.WriteProblem(w, apperr.Unauthenticated("verified request required"))
			return
		}
		body, err := r.GetBody()
		if err != nil || body == nil {
			apperr.WriteProblem(w, apperr.InvalidArgument("unreadable operation request"))
			return
		}
		defer body.Close()
		clone := r.WithContext(r.Context())
		clone.Body = body
		clone.GetBody = nil
		next.ServeHTTP(w, clone)
	})
}
