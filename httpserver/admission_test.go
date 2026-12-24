package httpserver

import (
	"context"
	"errors"
	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type countedBody struct {
	io.Reader
	closed int
}

func (b *countedBody) Close() error { b.closed++; return nil }

func TestAdmissionPreservesRequest(t *testing.T) {
	const raw = " { \"a\":1 }\n"
	r := httptest.NewRequest("POST", "/signed?q=1", nil)
	r = r.WithContext(appkit.WithActor(r.Context(), appkit.Actor{UserID: "u"}))
	body := &countedBody{Reader: strings.NewReader(raw)}
	r.Body = body
	var calls, releases int
	var late func(int64) ([]byte, error)
	check := func(ctx context.Context, in AdmissionRequest) (Permit, error) {
		actor, ok := appkit.ActorFrom(ctx)
		if !ok || actor.UserID != "u" || in.Method != "POST" || in.URL.Path != "/signed" {
			t.Fatal("missing metadata")
		}
		in.URL.Path = "/other"
		late = in.ReadBody
		b, err := in.ReadBody(int64(len(raw)))
		if err != nil || string(b) != raw {
			t.Fatal(err)
		}
		b[0] = 'x'
		in.OnRelease(func() { releases++ })
		return Permit{}, nil
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if _, err := late(20); err == nil {
			t.Fatal("late read allowed")
		}
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != raw || r.URL.Path != "/signed" || releases != 0 {
			t.Fatal("request changed or released early")
		}
		_ = r.Body.Close()
	})
	Admit(slog.Default(), check)(next).ServeHTTP(httptest.NewRecorder(), r)
	if calls != 1 || releases != 1 || body.closed != 1 {
		t.Fatal(calls, releases, body.closed)
	}
}

func TestAdmissionStopsDispatch(t *testing.T) {
	for _, tt := range []struct {
		name   string
		limit  int64
		status int
	}{
		{"denied", 0, 429}, {"large", 1, 413}, {"invalid", -1, 500}, {"repeated", 4, 500},
	} {
		t.Run(tt.name, func(t *testing.T) {
			releases := 0
			check := func(_ context.Context, in AdmissionRequest) (Permit, error) {
				in.OnRelease(func() { releases++ })
				p := Permit{RetryAfterSeconds: 3}
				if tt.limit == 0 {
					return p, apperr.New("BUSY", 429, "busy")
				}
				_, _ = in.ReadBody(tt.limit)
				_, _ = in.ReadBody(tt.limit)
				return p, nil
			}
			w := httptest.NewRecorder()
			next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("dispatched") })
			Admit(slog.Default(), check)(next).ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader("data")))
			if w.Code != tt.status || releases != 1 || w.Header().Get("Retry-After") != "3" {
				t.Fatal(w.Code, releases)
			}
		})
	}
}
func TestAdmissionReleasesOnPanic(t *testing.T) {
	releases := 0
	check := func(_ context.Context, in AdmissionRequest) (Permit, error) {
		in.OnRelease(func() { releases++ })
		return Permit{}, nil
	}
	e := errors.New("test")
	defer func() {
		if recover() != e || releases != 1 {
			t.Fatal("panic or release lost")
		}
	}()
	Admit(slog.Default(), check)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(e) })).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}

func TestAdmissionReleasesWhenCheckPanics(t *testing.T) {
	var order string
	var late func(func())
	check := func(_ context.Context, in AdmissionRequest) (Permit, error) {
		late = in.OnRelease
		in.OnRelease(func() { order += "a" })
		in.OnRelease(func() { order += "b" })
		panic("after registration")
	}
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected dispatch") })
	log := slog.New(slog.DiscardHandler)
	h := Recover(log)(Admit(log, check)(next))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 500 || order != "ba" {
		t.Fatal(w.Code, order)
	}
	late(func() { order += "c" })
	if order != "bac" {
		t.Fatal(order)
	}
}

func TestAdmissionIsolatesSteps(t *testing.T) {
	const body = " { \"q\": 1 }\n"
	r := httptest.NewRequest("POST", "/catalog?q=1", strings.NewReader(body))
	r.Header.Set("X-Receipt", "original")
	r = r.WithContext(appkit.WithActor(r.Context(), appkit.Actor{Perms: []string{"catalog:read"}}))
	calls := 0
	verify := func(ctx context.Context, h func(string) string, raw []byte) {
		t.Helper()
		a, ok := appkit.ActorFrom(ctx)
		if !ok || a.Perms[0] != "catalog:read" || h("X-Receipt") != "original" || string(raw) != body {
			t.Fatal("step changed another step's input")
		}
		calls++
		a.Perms[0] = "untrusted"
		raw[0] = '!'
	}
	check := func(ctx context.Context, in AdmissionRequest) (Permit, error) {
		raw, err := in.ReadBody(128)
		if err != nil {
			t.Fatal(err)
		}
		verify(ctx, in.Header, raw)
		return Permit{}, nil
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		verify(r.Context(), r.Header.Get, raw)
	})
	Admit(nil, check)(Admit(nil, check)(next)).ServeHTTP(httptest.NewRecorder(), r)
	if calls != 3 {
		t.Fatal(calls)
	}
}

func TestAdmissionProtocolRejection(t *testing.T) {
	const denied = `{"error":"denied"}`
	for _, tc := range []struct {
		status int
		body   string
		want   int
		read   bool
	}{
		{403, denied, 403, false}, {503, denied, 503, true}, {200, denied, 500, false}, {600, denied, 500, false}, {400, "bad", 500, false},
	} {
		w := httptest.NewRecorder()
		check := func(_ context.Context, r AdmissionRequest) (Permit, error) {
			if tc.read {
				_, _ = r.ReadBody(1)
			}
			data := []byte(tc.body)
			err := RejectJSON(tc.status, data)
			data[0] = '!'
			return Permit{RetryAfterSeconds: 2}, err
		}
		Admit(nil, check)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected dispatch") })).ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader("abc")))
		if w.Code != tc.want || w.Header().Get("Retry-After") != "2" {
			t.Fatalf("%+v: %d", tc, w.Code)
		}
		if tc.want != 500 && (w.Header().Get("Content-Type") != "application/json" || w.Body.String() != denied) {
			t.Fatal(w.Body)
		}
	}
}

func TestAdmissionLimitsHeaderAccess(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	reserved := []string{"Authorization", "Cookie", "Proxy-Authorization", "X-Service-Authorization", "X-Tenant-ID", "X-Merchant-ID", "X-Caller", "X-Step-Up", "X-Actor-ID", "X-Actor-Perms", "X-Actor-Extra"}
	for _, key := range reserved {
		r.Header.Set(key, "private")
	}
	r.Header.Add("X-Ambiguous", "a")
	r.Header.Add("X-Ambiguous", "b")
	r.Header.Set("X-Receipt", "ok")
	var late func(string) string
	check := func(_ context.Context, in AdmissionRequest) (Permit, error) {
		late = in.Header
		for _, key := range append(reserved, "X-Ambiguous") {
			if in.Header(key) != "" || in.Header(strings.ToLower(key)) != "" {
				t.Fatal(key)
			}
		}
		if in.Header("x-receipt") != "ok" {
			t.Fatal("missing custom header")
		}
		return Permit{}, nil
	}
	Admit(nil, check)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if late("X-Receipt") != "" || r.Header.Get("Authorization") != "private" {
			t.Fatal("header lifetime or mutation")
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
}
