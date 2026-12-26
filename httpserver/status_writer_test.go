package httpserver

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

type headerTrace struct {
	http.ResponseWriter
	codes []int
}

func (w *headerTrace) WriteHeader(code int) {
	w.codes = append(w.codes, code)
}

func TestStatusWriterFirstFinalResponse(t *testing.T) {
	for _, tc := range []struct {
		name  string
		codes []int
		want  int
	}{
		{"early hints then final", []int{103, 103, 204, 500}, 204},
		{"continue then implicit 200", []int{100}, 200},
		{"switching protocols", []int{103, 101}, 101},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := &headerTrace{ResponseWriter: httptest.NewRecorder()}
			w := &statusWriter{ResponseWriter: dst}
			for _, code := range tc.codes {
				w.WriteHeader(code)
			}
			if tc.want == http.StatusOK {
				if _, err := w.Write([]byte("ok")); err != nil {
					t.Fatal(err)
				}
			}
			if w.status != tc.want || !slices.Equal(dst.codes, tc.codes) {
				t.Fatalf("status %d, forwarded %v, want %d and %v", w.status, dst.codes, tc.want, tc.codes)
			}
		})
	}
}
