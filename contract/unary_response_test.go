package contract_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract"
)

type observedUnaryBody struct {
	io.Reader
	readErr, closeErr error
	bytes, closes     int
}

func (b *observedUnaryBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.bytes += n
	if n > 0 && b.readErr != nil {
		return n, b.readErr
	}
	return n, err
}
func (b *observedUnaryBody) Close() error { b.closes++; return b.closeErr }

func TestDecodeUnaryResponse(t *testing.T) {
	const maxBytes = 4 << 20
	const payload = `{"n":1}`
	type reply struct {
		N int `json:"n"`
	}
	readErr, closeErr := errors.New("read failed"), errors.New("close failed")
	for _, tt := range []struct {
		name        string
		status      int
		body        string
		length      int64
		read, close error
		want        string
	}{
		{"exact", 200, payload + strings.Repeat(" ", maxBytes-len(payload)), -1, nil, nil, ""},
		{"valid prefix", 200, payload + strings.Repeat(" ", maxBytes), 1, nil, nil, contract.CodeResponseTooLarge},
		{"error body", 502, strings.Repeat(" ", maxBytes+1), -1, nil, nil, contract.CodeResponseTooLarge},
		{"problem", 403, `{"code":"NOT_ALLOWED","status":403}`, -1, nil, nil, "NOT_ALLOWED"},
		{"malformed", 200, `{"n":1}{}`, -1, nil, nil, apperr.CodeInternal},
		{"close", 200, payload, -1, nil, closeErr, apperr.CodeUnavailable},
		{"read and close", 200, payload, -1, readErr, closeErr, apperr.CodeUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := &observedUnaryBody{Reader: strings.NewReader(tt.body), readErr: tt.read, closeErr: tt.close}
			got, err := contract.DecodeUnaryResponse[reply](&http.Response{StatusCode: tt.status, Body: body, ContentLength: tt.length})
			if body.closes != 1 || body.bytes != min(len(tt.body), maxBytes+1) {
				t.Fatalf("closed %d times after reading %d bytes", body.closes, body.bytes)
			}
			if tt.want == "" {
				if err != nil || got.N != 1 {
					t.Fatalf("got %+v, %v", got, err)
				}
				return
			}
			if got != (reply{}) || !apperr.Is(err, tt.want) {
				t.Fatalf("got %+v, %v, want %s", got, err, tt.want)
			}
			if tt.want == contract.CodeResponseTooLarge && apperr.From(err).Status() != http.StatusBadGateway {
				t.Fatal("expected 502")
			}
			for _, cause := range []error{tt.read, tt.close} {
				if cause != nil && !errors.Is(err, cause) {
					t.Errorf("missing cause %v", cause)
				}
			}
		})
	}
}
func TestDecodeUnaryResponseMissingBody(t *testing.T) {
	for _, r := range []*http.Response{nil, {}} {
		if _, err := contract.DecodeUnaryResponse[struct{}](r); !apperr.Is(err, apperr.CodeUnavailable) {
			t.Errorf("missing body: %v", err)
		}
	}
}
