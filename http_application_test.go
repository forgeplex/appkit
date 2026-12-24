package appkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func applicationRequest(t *testing.T, h http.Handler, method, path, session string, want int) http.Header {
	t.Helper()
	w := httptest.NewRecorder()
	ctx := WithActor(t.Context(), Actor{UserID: "untrusted", Perms: []string{"pages:read"}})
	req := httptest.NewRequestWithContext(ctx, method, path, nil)
	req.Header.Set("Session", session)
	h.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s with %q: %d, want %d", method, path, session, w.Code, want)
	}
	return w.Header()
}

func TestApplicationLocalHTTP(t *testing.T) {
	const page = "internal/page"
	const other = "internal/news"
	const addr = "127.0.0.1:0"
	declarations := []HTTPBinding{
		{Service: page, Module: "pages"}, {Service: other, Module: "pages"},
		{Entry: "front", Service: page, Module: "pages"}, {Entry: "front", Service: other, Module: "pages"},
		{Entry: "staff", Service: page, Module: "pages"},
	}
	plan := DeclareHTTP(declarations...)
	clear(declarations)
	names := []string{page}
	subset := []HTTPSelection{{Entry: "staff"}, {Services: names}}
	selected := SelectHTTP(subset...)
	clear(subset)
	clear(names)
	for _, tc := range []struct {
		name        string
		opts        []Option
		pages, news []string
	}{
		{"all", nil, []string{"", "front", "staff"}, []string{"", "front"}},
		{"explicit subset", []Option{selected}, []string{"", "staff"}, nil},
		{"entire entry", []Option{SelectHTTP(HTTPSelection{Entry: "front"})}, []string{"front"}, []string{"front"}},
		{"default alone", []Option{SelectHTTP(HTTPSelection{})}, []string{""}, []string{""}},
		{"empty selection", []Option{SelectHTTP()}, nil, nil},
		{"target filter", []Option{Target("other"), SelectHTTP(HTTPSelection{Entry: "front"})}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pages := ModuleFunc("pages", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "pages:read"})
				return nil
			})
			unrelated := ModuleFunc("other", func(r *Registry) error {
				r.MountPublic("GET /implicit", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(203) }))
				return nil
			})
			built := map[string]int{}
			modules := BindModuleHTTP([]Module{pages, unrelated}, map[string]func(*Registry){
				"pages": func(r *Registry) {
					for _, service := range []string{page, other} {
						entries := r.HTTPEntries(service)
						if len(entries) == 0 {
							continue
						}
						// The generator resolves one shared Handler then mounts independently.
						clear(r.HTTPEntries(service))
						r.Setup(func(context.Context) error {
							built[service]++
							h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
								actor, _ := ActorFrom(req.Context())
								w.Header().Set("Actor", actor.UserID)
								w.WriteHeader(204)
							})
							for _, entry := range entries {
								pattern := "GET /" + service
								if entry == "" {
									r.MountPermission(pattern, "pages:read", h)
								} else {
									r.Surface(entry).MountPermission(pattern, "pages:read", h)
								}
							}
							return nil
						})
					}
				},
			})
			auth := func(name string) func(http.Handler) http.Handler {
				return func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if _, ok := ActorFrom(r.Context()); ok {
							t.Error("actor crossed entry boundary")
						}
						session := r.Header.Get("Session")
						if session == name || session == "without-permission" {
							a := Actor{UserID: name}
							if session == name {
								a.Perms = []string{"pages:read"}
							}
							r = r.WithContext(WithActor(r.Context(), a))
						}
						next.ServeHTTP(w, r)
					})
				}
			}
			opts := append([]Option{Security(SecurityMixed), Pprof(), Middleware(auth("main")), Surface("front", addr, SurfaceMiddleware(auth("front"))), Surface("staff", addr, SurfaceMiddleware(auth("staff")))}, tc.opts...)
			app := New(modules, append(opts, plan)...)
			if err := app.BuildHandlers(t.Context()); err != nil {
				t.Fatal(err)
			}
			for service, want := range map[string][]string{page: tc.pages, other: tc.news} {
				if built[service] > 1 || (built[service] == 1) != (len(want) > 0) {
					t.Fatal(service, built)
				}
				var entries []string
				for _, route := range app.Routes() {
					if route.Pattern == "GET /"+service {
						if route.Permission != "pages:read" || route.Module != "pages" {
							t.Fatal(route)
						}
						entries = append(entries, route.Surface)
					}
				}
				if !slices.Equal(entries, want) {
					t.Fatalf("%s got %q want %q", service, entries, want)
				}
				for _, name := range []string{"", "front", "staff"} {
					h := app.SurfaceHandler(name)
					session := name
					if name == "" {
						h = app.Handler()
						session = "main"
					}
					if h == nil {
						if name == "" || slices.Contains(want, name) {
							t.Fatal("missing listener", name)
						}
						continue
					}
					if !slices.Contains(want, name) {
						applicationRequest(t, h, "GET", "/"+service, session, 404)
						continue
					}
					applicationRequest(t, h, "GET", "/"+service, "", 401)
					applicationRequest(t, h, "GET", "/"+service, "without-permission", 403)
					applicationRequest(t, h, "GET", "/"+service, "wrong-listener", 401)
					if got := applicationRequest(t, h, "GET", "/"+service, session, 204).Get("Actor"); got != session {
						t.Fatal(got)
					}
				}
			}
			applicationRequest(t, app.Handler(), "GET", "/implicit", "", 203)
			applicationRequest(t, app.Handler(), "GET", "/healthz", "", 200)
			applicationRequest(t, app.Handler(), "GET", "/debug/pprof/", "", 401)
		})
	}
}

func TestApplicationHTTPSelectionFailures(t *testing.T) {
	const service = "internal/doc"
	b := HTTPBinding{Entry: "desk", Service: service, Module: "docs"}
	plan := DeclareHTTP(b)
	explicit := SelectHTTP(HTTPSelection{Entry: "desk", Services: []string{service}})
	desk := Surface("desk", ":0")
	for _, tc := range []struct {
		name string
		opts []Option
	}{
		{"unknown entry", []Option{plan, SelectHTTP(HTTPSelection{Entry: "other"})}},
		{"undeclared service", []Option{plan, SelectHTTP(HTTPSelection{Entry: "desk", Services: []string{"internal/other"}})}},
		{"undeclared selection", []Option{explicit}},
		{"duplicate service", []Option{DeclareHTTP(b, b), SelectHTTP()}},
		{"duplicate option", []Option{plan, SelectHTTP(), explicit}},
		{"duplicate selected service", []Option{plan, SelectHTTP(HTTPSelection{Entry: "desk", Services: []string{service, service}})}},
		{"duplicate selected entry", []Option{plan, SelectHTTP(HTTPSelection{Entry: "desk"}, HTTPSelection{Entry: "desk"})}},
		{"empty list", []Option{plan, SelectHTTP(HTTPSelection{Entry: "desk", Services: []string{}})}},
		{"inconsistent owner", []Option{DeclareHTTP(b, HTTPBinding{Service: service, Module: "other"}), SelectHTTP()}},
		{"missing module", []Option{DeclareHTTP(HTTPBinding{Service: service}), SelectHTTP()}},
		{"reserved default", []Option{DeclareHTTP(HTTPBinding{Service: service, Module: "docs", Entry: "default"}), SelectHTTP()}},
		{"invalid surface", []Option{DeclareHTTP(HTTPBinding{Service: service, Module: "docs", Entry: "bad/name"}), SelectHTTP()}},
		{"invalid service", []Option{DeclareHTTP(HTTPBinding{Service: "internal/../doc", Module: "docs"}), SelectHTTP()}},
		{"reserved module", []Option{DeclareHTTP(HTTPBinding{Service: service, Module: "remote"}), SelectHTTP()}},
		{"absent module", []Option{plan, desk, explicit}},
		{"filtered module", []Option{plan, desk, explicit, Target("other")}},
		{"restricted module", []Option{plan, desk, explicit}},
		{"unassigned entry", []Option{plan}},
		{"undeclared caller", []Option{DeclareHTTP(HTTPBinding{Service: service, Module: "other"}), SelectHTTP()}},
		{"headless default", []Option{DeclareHTTP(HTTPBinding{Service: service, Module: "docs"}), Headless()}},
		{"duplicate surface", []Option{plan, desk, desk}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := ModuleFunc("other", func(r *Registry) error {
				r.Setup(func(context.Context) error { t.Fatal("invalid declaration reached Setup"); return nil })
				return nil
			})
			doc := ModuleFunc("docs", func(*Registry) error { return nil })
			if tc.name == "restricted module" {
				doc = WithoutHTTP(doc)
			}
			list := []Module{other}
			if tc.name != "absent module" {
				list = append(list, doc)
			}
			mods := BindModuleHTTP(list, map[string]func(*Registry){"docs": func(r *Registry) { r.HTTPEntries(service) }})
			if err := New(mods, append(tc.opts, Security(SecurityMixed))...).BuildHandlers(t.Context()); err == nil {
				t.Fatal("invalid HTTP selection accepted")
			}
		})
	}
}

func TestApplicationProtocolHTTP(t *testing.T) {
	public := ProtocolRoute{Protocol: "files.View", Pattern: "GET /file/{id}", Public: true}
	signed := ProtocolRoute{Protocol: "files.Notify", Pattern: "POST /event", Scheme: "partner", Policy: "notify"}
	routes := []ProtocolRoute{public, signed}
	plan := DeclareHTTP(HTTPBinding{Service: "files", Protocols: routes}, HTTPBinding{Entry: "edge", Service: "files", Protocols: routes}, HTTPBinding{Entry: "web", Service: "files", Protocols: routes})
	clear(routes)
	for _, tc := range []struct {
		name string
		opts []Option
		want []string
	}{
		{"all", nil, []string{"", "edge", "web"}},
		{"single", []Option{SelectHTTP(HTTPSelection{Entry: "edge", Services: []string{"files"}})}, []string{"edge"}},
		{"none", []Option{SelectHTTP()}, nil},
		{"headless", []Option{Headless(), SelectHTTP(HTTPSelection{Entry: "web"}, HTTPSelection{Entry: "edge"})}, []string{"edge", "web"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registrations, wraps := 0, 0
			mod := ModuleFunc("files", func(r *Registry) error {
				registrations++
				h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("ID", r.PathValue("id"))
					w.WriteHeader(202)
				})
				r.AuthScheme(AuthSchemeDecl{Name: "partner"}, func(policy string, next http.Handler) http.Handler {
					wraps++
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if policy != "notify" || r.Header.Get("Session") != "verified" {
							w.WriteHeader(401)
							return
						}
						next.ServeHTTP(w, r)
					})
				})
				r.AuthPolicies(AuthPolicyDecl{Scheme: "partner", Code: "notify"})
				r.MountPublic(public.Pattern, h)
				r.MountAuthScheme(signed.Pattern, signed.Scheme, signed.Policy, h)
				r.MountOperation("Read", "GET /read", "", h)
				r.MountPublic("GET /file/private", http.NotFoundHandler())
				r.MountInternalService("POST /private", h)
				r.Setup(func(context.Context) error { r.MountPublic("GET /late", h); return nil })
				return nil
			})
			guard := func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if _, ok := ActorFrom(r.Context()); ok {
						t.Error("caller-selected identity")
					}
					if r.Header.Get("Session") == "blocked" {
						w.WriteHeader(403)
						return
					}
					w.Header().Add("Chain", "root")
					next.ServeHTTP(w, r)
				})
			}
			mark := func(name string) SurfaceOption {
				return SurfaceMiddleware(func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Add("Chain", name); next.ServeHTTP(w, r) })
				})
			}
			opts := []Option{plan, Security(SecurityMixed), Middleware(guard), Surface("edge", ":0", mark("edge")), Surface("web", ":0", mark("web"))}
			if tc.name != "headless" {
				opts = append(opts, ExposeOperations(OperationBinding{Operation: "files.Read", Audience: "public"}))
			}
			app := New([]Module{mod}, append(opts, tc.opts...)...)
			if err := app.BuildHandlers(t.Context()); err != nil {
				t.Fatal(err)
			}
			if registrations != 1 || wraps != len(tc.want) {
				t.Fatal(registrations, wraps)
			}
			var got []string
			for _, route := range app.Routes() {
				if route.Pattern == signed.Pattern {
					if route.AuthScheme != signed.Scheme || route.AuthPolicy != signed.Policy {
						t.Fatal(route)
					}
					got = append(got, route.Surface)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("destinations %q want %q", got, tc.want)
			}
			for _, entry := range []string{"", "edge", "web"} {
				h := app.SurfaceHandler(entry)
				chain := "root," + entry
				if entry == "" {
					h = app.Handler()
					chain = "root"
				}
				if h == nil {
					if slices.Contains(tc.want, entry) {
						t.Fatal(entry)
					}
					continue
				}
				if entry == "" {
					applicationRequest(t, h, "GET", "/read", "", 202)
				} else {
					applicationRequest(t, h, "GET", "/read", "", 404)
				}
				applicationRequest(t, h, "POST", "/private", "", 404)
				applicationRequest(t, h, "GET", "/late", "", 404)
				if !slices.Contains(tc.want, entry) {
					applicationRequest(t, h, "GET", "/file/one", "", 404)
					applicationRequest(t, h, "POST", "/event", "verified", 404)
					continue
				}
				header := applicationRequest(t, h, "GET", "/file/private", "", 202)
				if header.Get("ID") != "private" || strings.Join(header.Values("Chain"), ",") != chain {
					t.Fatal(header)
				}
				applicationRequest(t, h, "GET", "/file/one", "blocked", 403)
				applicationRequest(t, h, "POST", "/event", "", 401)
				applicationRequest(t, h, "POST", "/event", "verified", 202)
			}
		})
	}
}

func TestApplicationHTTPProtocolFailures(t *testing.T) {
	original := ProtocolRoute{Protocol: "files.View", Pattern: "GET /item", Public: true}
	binding := func(entry, service string, p ProtocolRoute) HTTPBinding {
		return HTTPBinding{Entry: entry, Service: service, Protocols: []ProtocolRoute{p}}
	}
	normal := binding("", "internal/files", original)
	changed := original
	changed.Public = false
	changed.Scheme = "token"
	changed.Policy = "view"
	moved := original
	moved.Pattern = "GET /another"
	alias := original
	alias.Protocol = "files.Alias"
	invalid := original
	invalid.Pattern = "GET /oops/{"
	unsafe := original
	unsafe.Public = false
	for _, tc := range []struct {
		name string
		opts []Option
	}{
		{"access changed on undeployed entry", []Option{DeclareHTTP(normal, binding("desk", "alternate", changed)), SelectHTTP()}},
		{"pattern changed on undeployed entry", []Option{DeclareHTTP(normal, binding("desk", "alternate", moved)), SelectHTTP()}},
		{"renamed protocol", []Option{DeclareHTTP(normal, binding("desk", "alternate", alias)), SelectHTTP()}},
		{"same service incomplete", []Option{DeclareHTTP(normal, binding("desk", "internal/files", moved)), SelectHTTP()}},
		{"duplicate source on same entry", []Option{DeclareHTTP(normal, binding("", "alternate", original)), SelectHTTP()}},
		{"invalid hidden pattern", []Option{DeclareHTTP(binding("", "other", invalid)), SelectHTTP()}},
		{"unclassified", []Option{DeclareHTTP(binding("", "other", unsafe)), SelectHTTP()}},
		{"mixed declarations", []Option{DeclareHTTP(normal), ExposeProtocols("", original), SelectHTTP()}},
		{"missing protocol", []Option{DeclareHTTP(binding("", "other", moved))}},
		{"policy mismatch", []Option{DeclareHTTP(binding("", "other", changed))}},
		{"headless", []Option{DeclareHTTP(normal), Headless()}},
		{"missing surface", []Option{DeclareHTTP(binding("desk", "other", original))}},
		{"target filtered", []Option{DeclareHTTP(normal), Target("other"), SelectHTTP(HTTPSelection{Services: []string{"internal/files"}})}},
		{"duplicate before setup", []Option{DeclareHTTP(normal)}},
		{"duplicate in setup", []Option{DeclareHTTP(normal)}},
		{"wrong source surface", []Option{DeclareHTTP(normal), Surface("desk", ":0")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			mod := ModuleFunc("files", func(r *Registry) error {
				h := http.NotFoundHandler()
				if tc.name == "wrong source surface" {
					r.Surface("desk").MountPublic(original.Pattern, h)
				} else {
					r.MountPublic(original.Pattern, h)
				}
				if tc.name == "duplicate before setup" {
					r.MountPublic(original.Pattern, h)
				}
				r.Setup(func(context.Context) error {
					called = true
					r.MountPublic(original.Pattern, h)
					return nil
				})
				return nil
			})
			other := ModuleFunc("other", func(*Registry) error { return nil })
			app := New([]Module{mod, other}, append(tc.opts, Security(SecurityMixed))...)
			if err := app.BuildHandlers(t.Context()); err == nil || called != (tc.name == "duplicate in setup") || app.Handler() != nil {
				t.Fatalf("err=%v, called=%v, routes=%v", err, called, app.Routes())
			}
		})
	}
}

// Removing the last domain protocol must not remove the listener's guard
// from a different local service sharing the entry.
func TestApplicationHTTPEntryGuard(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		opts         []Option
	}{
		{"same listener", "all", nil},
		{"domain filtered", "pages", nil},
		{"local service only", "all", []Option{SelectHTTP(HTTPSelection{Entry: "edge", Services: []string{"web"}})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := DeclareHTTP(
				HTTPBinding{Entry: "edge", Service: "web", Module: "pages"},
				HTTPBinding{Entry: "edge", Service: "protocol", Protocols: []ProtocolRoute{{Protocol: "files.View", Pattern: "GET /item", Public: true}}},
			)
			doc := ModuleFunc("files", func(r *Registry) error { r.MountPublic("GET /item", http.NotFoundHandler()); return nil })
			pages := ModuleFunc("pages", func(*Registry) error { return nil })
			mods := BindModuleHTTP([]Module{pages, doc}, map[string]func(*Registry){"pages": func(r *Registry) {
				for _, e := range r.HTTPEntries("web") {
					r.Surface(e).MountPublic("GET /page", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
				}
			}})
			guard := Middleware(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Session") != "yes" {
						w.WriteHeader(403)
						return
					}
					next.ServeHTTP(w, r)
				})
			})
			app := New(mods, append([]Option{Target(tc.target), Headless(), Security(SecurityMixed), plan, guard, Surface("edge", ":0")}, tc.opts...)...)
			if err := app.BuildHandlers(t.Context()); err != nil {
				t.Fatal(err)
			}
			h := app.SurfaceHandler("edge")
			applicationRequest(t, h, "GET", "/page", "", 403)
			applicationRequest(t, h, "GET", "/page", "yes", 204)
		})
	}
}

func TestApplicationHTTPListeners(t *testing.T) {
	const addr = "127.0.0.1:0"
	hostModule := func(name string) Module { return ModuleFunc(name, func(*Registry) error { return nil }) }
	domain := ModuleFunc("files", func(r *Registry) error {
		r.MountPublic("GET /item", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201) }))
		return nil
	})
	order := []Module{hostModule("before"), domain, hostModule("after")}
	var builds int
	attach := func(service string) func(*Registry) {
		return func(r *Registry) {
			entries := r.HTTPEntries(service)
			if len(entries) == 0 {
				return
			}
			r.Setup(func(context.Context) error {
				builds++
				h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
				for _, entry := range entries {
					path := "GET /" + service
					if entry == "" {
						r.MountPublic(path, h)
					} else {
						r.Surface(entry).MountPublic(path, h)
					}
				}
				return nil
			})
		}
	}
	modules := BindModuleHTTP(order, map[string]func(*Registry){"before": attach("first"), "after": attach("last")})
	var declarations []HTTPBinding
	for _, entry := range []string{"", "edge", "unused"} {
		declarations = append(declarations,
			HTTPBinding{Entry: entry, Service: "first", Module: "before"},
			HTTPBinding{Entry: entry, Service: "docs", Protocols: []ProtocolRoute{{Protocol: "files.Item", Pattern: "GET /item", Public: true}}},
			HTTPBinding{Entry: entry, Service: "last", Module: "after"},
		)
	}
	app := New(modules, Security(SecurityMixed), HTTPAddr(addr),
		Surface("edge", addr, SurfaceProbes(false)), Surface("unused", addr),
		DeclareHTTP(declarations...), SelectHTTP(HTTPSelection{}, HTTPSelection{Entry: "edge"}))
	host, err := app.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := host.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if builds != 2 {
		t.Fatalf("got %d constructors, want 2", builds)
	}
	if _, active := host.SurfaceAddr("unused"); active {
		t.Fatal("unselected port opened")
	}
	edge, active := host.SurfaceAddr("edge")
	if !active || host.Addr() == "" || edge == host.Addr() {
		t.Fatal("listeners", host.Addr(), edge)
	}
	client := http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	for entry, addr := range map[string]string{"": host.Addr(), "edge": edge} {
		var names []string
		for _, route := range host.SurfaceRoutes(entry) {
			names = append(names, route.Module)
		}
		if !slices.Equal(names, []string{"before", "files", "after"}) {
			t.Fatal(entry, names)
		}
		probe := 200
		if entry != "" {
			probe = 404
		}
		for path, want := range map[string]int{"/first": 204, "/item": 201, "/last": 204, "/readyz": probe} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := res.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != want {
				t.Fatalf("entry %q %s status=%d want=%d", entry, path, res.StatusCode, want)
			}
		}
	}
}

func TestApplicationHTTPMissingAccess(t *testing.T) {
	// An explicit destination cannot relax the registered source's policy,
	// supply a missing permission, or override an incompatible listener mode.
	signed := ProtocolRoute{Protocol: "partner.Hook", Pattern: "POST /notify", Scheme: "signed", Policy: "notify"}
	for _, mode := range []string{"policy", "permission", "listener", "missing attachment"} {
		t.Run(mode, func(t *testing.T) {
			plan := DeclareHTTP(HTTPBinding{Entry: "edge", Service: "web", Module: "pages", Protocols: []ProtocolRoute{signed}})
			partner := ModuleFunc("partner", func(r *Registry) error {
				r.AuthScheme(AuthSchemeDecl{Name: signed.Scheme}, func(_ string, h http.Handler) http.Handler { return h })
				if mode != "policy" {
					r.AuthPolicies(AuthPolicyDecl{Scheme: signed.Scheme, Code: signed.Policy})
				}
				r.MountAuthScheme(signed.Pattern, signed.Scheme, signed.Policy, http.NotFoundHandler())
				return nil
			})
			pages := ModuleFunc("pages", func(*Registry) error { return nil })
			mods := []Module{partner, pages}
			if mode != "missing attachment" {
				mods = BindModuleHTTP(mods, map[string]func(*Registry){"pages": func(r *Registry) {
					if mode != "permission" {
						r.Permissions(PermissionDecl{Code: "pages:read"})
					}
					entries := r.HTTPEntries("web")
					r.Setup(func(context.Context) error {
						for _, e := range entries {
							r.Surface(e).MountPermission("GET /page", "pages:read", http.NotFoundHandler())
						}
						return nil
					})
				}})
			}
			security := SecurityMixed
			if mode == "listener" {
				security = SecurityInternalService
			}
			app := New(mods, plan, Security(SecurityMixed), Surface("edge", ":0", SurfaceSecurityMode(security)))
			if err := app.BuildHandlers(t.Context()); err == nil || app.Handler() != nil || app.SurfaceHandler("edge") != nil {
				t.Fatalf("invalid listener accepted: %v %v", err, app.Routes())
			}
		})
	}
}
