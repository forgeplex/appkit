package appkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNamedOperations(t *testing.T) {
	files := ModuleFunc("files", func(r *Registry) error {
		r.Permissions(PermissionDecl{Code: "files:read", Name: "Read", Category: "files"})
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
		r.MountOperation("Read", "GET /read", "files:read", h)
		// Generated PostgreSQL modules register a public readiness handler.
		// Only named listener probes should be visible on a restricted host.
		r.MountPublic("GET /files/ping", h)
		r.Setup(func(context.Context) error { r.Surface("public").MountPublic("GET /late", h); return nil })
		r.MountOperation("Hidden", "GET /hidden", "", h)
		return nil
	})
	info := ModuleFunc("info", func(r *Registry) error {
		r.MountOperation("Status", "GET /status", "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(202) }))
		return nil
	})
	guard := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := ActorFrom(r.Context()); ok {
				t.Error("caller supplied actor crossed the listener")
			}
			if r.Header.Get("Reject") != "" {
				w.WriteHeader(403)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	session := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Session") == "valid" {
				r = r.WithContext(WithActor(r.Context(), Actor{UserID: "alice", TenantID: "org", Perms: []string{"files:read"}}))
			}
			next.ServeHTTP(w, r)
		})
	}
	app := New([]Module{files, info}, Headless(), Security(SecurityMixed), Middleware(guard),
		ExposeOperations(OperationBinding{Operation: "files.Read", Audience: "user"}, OperationBinding{Operation: "info.Status", Audience: "public"}),
		Surface("private", "127.0.0.1:0", SurfaceOperations("files"), SurfaceMiddleware(session)),
		Surface("public", "127.0.0.1:0", SurfaceOperations("info")))
	if err := app.BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, path, session, reject string
		want                        int
	}{
		{"private", "/files/ping", "", "", 404}, {"public", "/late", "", "", 404},
		{"private", "/read", "valid", "", 204}, {"private", "/read", "", "", 401}, {"public", "/read", "valid", "", 404},
		{"public", "/status", "", "", 202}, {"private", "/status", "valid", "", 404}, {"private", "/hidden", "valid", "", 404},
		{"public", "/status", "", "x", 403}, {"private", "/read", "valid", "x", 403},
	} {
		w := httptest.NewRecorder()
		ctx := WithActor(context.Background(), Actor{UserID: "injected", Perms: []string{"files:read"}})
		r := httptest.NewRequestWithContext(ctx, "GET", tt.path, nil)
		r.Header.Set("Session", tt.session)
		r.Header.Set("Reject", tt.reject)
		app.SurfaceHandler(tt.name).ServeHTTP(w, r)
		if w.Code != tt.want {
			t.Errorf("%v: got %d", tt, w.Code)
		}
	}
}

func TestNamedOperationPreflight(t *testing.T) {
	const addr = "127.0.0.1:0"
	only := func(module string) Option { return Surface("private", addr, SurfaceOperations(module)) }
	binding := ExposeOperations(OperationBinding{Operation: "files.Status", Audience: "public"})
	for _, tc := range []struct {
		name string
		opts []Option
	}{
		{"mixed-default", []Option{binding, only("files")}},
		{"same-surface-twice", []Option{Headless(), binding, Surface("private", addr, SurfaceOperations("files", "files"))}},
		{"two-owners", []Option{Headless(), binding, only("files"), Surface("other", addr, SurfaceOperations("files"))}},
		{"unexposed", []Option{Headless(), only("files")}},
		{"typo", []Option{Headless(), binding, only("file")}},
		{"missing-owner", []Option{Headless(), binding, only("files"), ExposeOperations(OperationBinding{Operation: "info.Status", Audience: "public"})}},
		{"unbound", []Option{Headless(), binding, only("files"), ExposeOperations(OperationBinding{Operation: "files.NotMounted", Audience: "public"})}},
		{"missing-session-policy", []Option{Headless(), binding, only("files"), ExposeOperations(OperationBinding{Operation: "files.Read", Audience: "user", Provider: "files", Policy: "check"})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := 0
			files := ModuleFunc("files", func(r *Registry) error {
				r.Setup(func(context.Context) error { setup++; return nil })
				r.Permissions(PermissionDecl{Code: "files:read", Name: "Read", Category: "files"})
				r.MountOperation("Read", "GET /read", "files:read", http.NotFoundHandler())
				r.MountOperation("Status", "GET /status", "", http.NotFoundHandler())
				return nil
			})
			info := ModuleFunc("info", func(r *Registry) error {
				r.MountOperation("Status", "GET /other", "", http.NotFoundHandler())
				return nil
			})
			app := New([]Module{files, info}, append([]Option{Security(SecurityMixed)}, tc.opts...)...)
			if err := app.BuildHandlers(t.Context()); err == nil || setup != 0 {
				t.Fatalf("preflight err=%v setup=%d", err, setup)
			}
		})
	}
}

func TestNamedOperationsSelectedListener(t *testing.T) {
	const addr = "127.0.0.1:0"
	module := func(name string) Module {
		return ModuleFunc(name, func(r *Registry) error {
			r.MountOperation("Status", "GET /status", "", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			return nil
		})
	}
	app := New([]Module{module("files"), module("info")}, Target("files"), Headless(), Security(SecurityMixed),
		ExposeOperations(OperationBinding{Operation: "files.Status", Audience: "public"}, OperationBinding{Operation: "info.Status", Audience: "public"}),
		Surface("one", addr, SurfaceOperations("files")), Surface("two", addr, SurfaceOperations("info")))
	host, err := app.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := host.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if _, ok := host.SurfaceAddr("two"); ok {
		t.Error("inactive port")
	}
	address, ok := host.SurfaceAddr("one")
	if !ok {
		t.Fatal("missing selected listener")
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+address+"/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatal(resp.StatusCode)
	}
}

// A process may share the generated exposure list but configure only the
// listeners of its own target. Selecting the other module must fail closed.
func TestNamedOperationsSharedExposureSingleSurface(t *testing.T) {
	for _, tc := range []struct {
		target string
		valid  bool
	}{
		{"files", true}, {"info", false}, {"files,info", false}, {"all", false},
	} {
		t.Run(tc.target, func(t *testing.T) {
			setup := 0
			module := func(name string) Module {
				return ModuleFunc(name, func(r *Registry) error {
					r.Setup(func(context.Context) error { setup++; return nil })
					r.MountOperation("Status", "GET /"+name, "", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
					return nil
				})
			}
			app := New([]Module{module("files"), module("info")}, Target(tc.target), Headless(), Security(SecurityMixed),
				ExposeOperations(OperationBinding{Operation: "files.Status", Audience: "public"}, OperationBinding{Operation: "info.Status", Audience: "public"}),
				Surface("one", "127.0.0.1:0", SurfaceOperations("files")))
			err := app.BuildHandlers(t.Context())
			if !tc.valid {
				if err == nil || setup != 0 {
					t.Fatalf("missing selected listener: error=%v setup=%d", err, setup)
				}
				return
			}
			if err != nil || setup != 1 {
				t.Fatalf("single target: error=%v setup=%d", err, setup)
			}
			for path, want := range map[string]int{"/files": http.StatusNoContent, "/info": http.StatusNotFound} {
				w := httptest.NewRecorder()
				app.SurfaceHandler("one").ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				if w.Code != want {
					t.Errorf("%s: got %d, want %d", path, w.Code, want)
				}
			}
		})
	}
}
