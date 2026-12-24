package appkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProtocolSelection(t *testing.T) {
	public := ProtocolRoute{Protocol: "files.Lookup", Pattern: "GET /public/{id}", Public: true}
	signed := ProtocolRoute{Protocol: "files.Callback", Pattern: "POST /callback", Scheme: "partner", Policy: "notify"}
	for _, surface := range []string{"", "edge"} {
		t.Run("surface_"+surface, func(t *testing.T) {
			checks := 0
			m := ModuleFunc("files", func(r *Registry) error {
				r.AuthScheme(AuthSchemeDecl{Name: "partner", DisplayName: "Partner", Mechanism: "custom"}, func(policy string, next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
						checks++
						if policy != "notify" || q.Header.Get("X-Test") != "yes" {
							w.WriteHeader(401)
							return
						}
						next.ServeHTTP(w, q)
					})
				})
				r.AuthPolicies(AuthPolicyDecl{Scheme: "partner", Code: "notify", Name: "Notify", Category: "events"})
				h := http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
					w.Header().Set("X-ID", q.PathValue("id"))
					w.WriteHeader(202)
				})
				r.MountPublic(public.Pattern, h)
				r.MountAuthScheme(signed.Pattern, signed.Scheme, signed.Policy, h)
				r.MountPublic("GET /public/private", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { t.Error("second mux intercepted the request") }))
				r.MountPublic("GET /ping", h)
				r.MountInternalService("POST /rpc", h)
				r.MountOperation("Read", "GET /read", "", h)
				r.Setup(func(context.Context) error { r.MountPublic("GET /late", h); return nil })
				return nil
			})
			routes := []ProtocolRoute{public, signed}
			opts := []Option{Security(SecurityMixed), ExposeOperations(OperationBinding{Operation: "files.Read", Audience: "public"}), ExposeProtocols(surface, routes[0], routes[1:]...)}
			routes[0].Pattern = "GET /changed"
			routes[1].Pattern = "POST /changed"
			if surface != "" {
				opts = append(opts, Headless(), Surface(surface, ":0", SurfaceOperations("files")))
			}
			a := New([]Module{m}, opts...)
			if err := a.BuildHandlers(t.Context()); err != nil {
				t.Fatal(err)
			}
			h := a.Handler()
			if surface != "" {
				h = a.SurfaceHandler(surface)
			}
			for _, c := range []struct {
				method, path, header string
				status               int
			}{
				{"GET", "/public/private", "", 202}, {"GET", "/read", "", 202}, {"GET", "/ping", "", 404}, {"POST", "/rpc", "", 404}, {"GET", "/late", "", 404}, {"POST", "/callback", "", 401}, {"POST", "/callback", "yes", 202},
			} {
				w := httptest.NewRecorder()
				q := httptest.NewRequest(c.method, c.path, nil)
				q.Header.Set("X-Test", c.header)
				h.ServeHTTP(w, q)
				if w.Code != c.status || c.path == "/public/private" && w.Header().Get("X-ID") != "private" {
					t.Errorf("%s: %d %s", c.path, w.Code, w.Body)
				}
			}
			if checks != 2 {
				t.Fatalf("wrapper ran %d times", checks)
			}
		})
	}
}
func TestProtocolSelectionRequiresExactRoute(t *testing.T) {
	p := ProtocolRoute{Protocol: "docs.Lookup", Pattern: "GET /item", Public: true}
	for _, tc := range []struct {
		name    string
		routes  []ProtocolRoute
		surface string
	}{
		{"missing", []ProtocolRoute{{Protocol: "docs.Other", Pattern: "GET /other", Public: true}}, ""},
		{"repeat", []ProtocolRoute{p, p}, ""},
		{"listener", []ProtocolRoute{p}, "other"},
		{"policy", []ProtocolRoute{{Protocol: p.Protocol, Pattern: p.Pattern, Scheme: "client", Policy: "read"}}, ""},
		{"unclassified", []ProtocolRoute{{Protocol: p.Protocol, Pattern: p.Pattern}}, ""},
		{"internal", []ProtocolRoute{{Protocol: "docs.Call", Pattern: "GET /rpc", Public: true}}, ""},
		{"wrong domain", []ProtocolRoute{{Protocol: "other.Read", Pattern: p.Pattern, Public: true}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := ModuleFunc("docs", func(r *Registry) error {
				r.MountPublic(p.Pattern, http.NotFoundHandler())
				r.MountInternalService("GET /rpc", http.NotFoundHandler())
				r.Setup(func(context.Context) error { t.Fatal("invalid selection reached setup"); return nil })
				return nil
			})
			if err := New([]Module{mod}, Security(SecurityMixed), ExposeProtocols(tc.surface, tc.routes[0], tc.routes[1:]...)).BuildHandlers(t.Context()); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestProtocolListenerWithFilteredTarget(t *testing.T) {
	p := ProtocolRoute{Protocol: "docs.Lookup", Pattern: "GET /item", Public: true}
	modules := []Module{
		ModuleFunc("host", func(*Registry) error { return nil }),
		ModuleFunc("docs", func(r *Registry) error {
			r.MountPublic(p.Pattern, http.NotFoundHandler())
			return nil
		}),
	}
	for _, tc := range []struct {
		target, assigned string
		conflict         bool
	}{
		{"all", "events", false},
		{"all", "aux", true},
		{"host", "events", false},
		{"host", "aux", true},
		{"host", "", false}, // inactive protocols need no listener
	} {
		t.Run(tc.target+"_"+tc.assigned, func(t *testing.T) {
			opts := []Option{Security(SecurityMixed), Headless(), Target(tc.target), ExposeProtocols("events", p)}
			if tc.assigned == "" {
				opts = append(opts, Surface("aux", ":0"))
			} else {
				opts = append(opts, Surface(tc.assigned, ":0", SurfaceOperations("docs")))
			}
			err := New(modules, opts...).BuildHandlers(t.Context())
			if tc.conflict {
				if err == nil || !strings.Contains(err.Error(), `wrong listener for protocol docs.Lookup: assigned "aux", declared "events"`) {
					t.Fatalf("expected listener conflict, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A single @expose selects every published binding, each with its own
// access assertion. Different services may reference the same complete group.
func TestApplicationProtocolBindingGroup(t *testing.T) {
	read := ProtocolRoute{Protocol: "files.Item", Pattern: "GET /items/{id}", Public: true}
	write := ProtocolRoute{Protocol: read.Protocol, Pattern: "POST /items/{id}", Scheme: "partner", Policy: "update"}
	base := HTTPBinding{Service: "files", Protocols: []ProtocolRoute{read, write}}
	edge := HTTPBinding{Entry: "edge", Service: "alternate", Protocols: []ProtocolRoute{write, read}}
	for _, tc := range []struct {
		name        string
		opts        []Option
		main, named bool
	}{
		{"both", []Option{DeclareHTTP(base, edge)}, true, true},
		{"named only", []Option{DeclareHTTP(base, edge), SelectHTTP(HTTPSelection{Entry: "edge", Services: []string{"alternate"}})}, false, true},
		{"none", []Option{DeclareHTTP(base, edge), SelectHTTP()}, false, false},
		{"legacy", []Option{ExposeProtocols("", read, write)}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := ModuleFunc("files", func(r *Registry) error {
				r.AuthScheme(AuthSchemeDecl{Name: write.Scheme}, func(policy string, next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
						if policy != write.Policy || q.Header.Get("Session") != "verified" {
							w.WriteHeader(401)
							return
						}
						next.ServeHTTP(w, q)
					})
				})
				r.AuthPolicies(AuthPolicyDecl{Scheme: write.Scheme, Code: write.Policy})
				h := http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
					w.Header().Set("ID", q.PathValue("id"))
					w.WriteHeader(202)
				})
				r.MountPublic(read.Pattern, h)
				r.MountAuthScheme(write.Pattern, write.Scheme, write.Policy, h)
				r.MountPublic("GET /implicit", h)
				return nil
			})
			a := New([]Module{mod}, append(tc.opts, Security(SecurityMixed), Surface("edge", ":0"))...)
			if err := a.BuildHandlers(t.Context()); err != nil {
				t.Fatal(err)
			}
			for _, surface := range []struct {
				h      http.Handler
				active bool
			}{{a.Handler(), tc.main}, {a.SurfaceHandler("edge"), tc.named}} {
				if surface.h == nil {
					if surface.active {
						t.Fatal("missing listener")
					}
					continue
				}
				applicationRequest(t, surface.h, "GET", "/implicit", "", 404)
				if !surface.active {
					applicationRequest(t, surface.h, "GET", "/items/7", "", 404)
					applicationRequest(t, surface.h, "POST", "/items/7", "verified", 404)
					continue
				}
				if got := applicationRequest(t, surface.h, "GET", "/items/7", "", 202).Get("ID"); got != "7" {
					t.Fatal(got)
				}
				applicationRequest(t, surface.h, "POST", "/items/7", "", 401)
				applicationRequest(t, surface.h, "POST", "/items/7", "verified", 202)
			}
		})
	}
}

func TestApplicationRejectsPartialProtocolBindingGroups(t *testing.T) {
	read := ProtocolRoute{Protocol: "files.Item", Pattern: "GET /items/{id}", Public: true}
	write := ProtocolRoute{Protocol: read.Protocol, Pattern: "POST /items/{id}", Scheme: "partner", Policy: "update"}
	changed, renamed, weaker, alias, equivalent := write, write, write, write, read
	changed.Policy = "read"
	renamed.Pattern = "POST /other/{id}"
	weaker.Public, weaker.Scheme, weaker.Policy = true, "", ""
	alias.Protocol = "files.Other"
	equivalent.Pattern = "GET /items/{name}"
	bind := func(surface, service string, routes ...ProtocolRoute) HTTPBinding {
		return HTTPBinding{Entry: surface, Service: service, Protocols: routes}
	}
	base := bind("", "files", read, write)
	onEdge := func(routes ...ProtocolRoute) HTTPBinding { return bind("edge", "alternate", routes...) }
	for _, tc := range []struct {
		name     string
		bindings []HTTPBinding
	}{
		{"missing last", []HTTPBinding{base, onEdge(read)}},
		{"missing first", []HTTPBinding{onEdge(write), base}},
		{"same size but moved path", []HTTPBinding{base, onEdge(read, renamed)}},
		{"different policy", []HTTPBinding{base, onEdge(read, changed)}},
		{"made public", []HTTPBinding{base, onEdge(read, weaker)}},
		{"renamed protocol", []HTTPBinding{base, onEdge(read, alias)}},
		{"duplicate", []HTTPBinding{base, onEdge(read, read)}},
		{"conflicting wildcard", []HTTPBinding{bind("", "files", read, equivalent)}},
		{"split on one listener", []HTTPBinding{bind("", "files", read), bind("", "more", write)}},
		{"split on second listener", []HTTPBinding{base, onEdge(read), bind("edge", "more", write)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := ModuleFunc("files", func(*Registry) error { return nil })
			app := New([]Module{mod}, Security(SecurityMixed), Surface("edge", ":0"), DeclareHTTP(tc.bindings...), SelectHTTP())
			if err := app.BuildHandlers(t.Context()); err == nil || app.Handler() != nil {
				t.Fatal("invalid hidden protocol group accepted")
			}
		})
	}
}
