package boundary

import (
	"github.com/forgeplex/appkit/internal/assembly"
	"strings"
	"testing"
)

func TestHTTPProviderReview(t *testing.T) {
	for _, target := range []bool{false, true} {
		key := "alpha.Submit"
		if target {
			key = "alpha/" + key
		}
		t.Run(key, func(t *testing.T) {
			fixture := func(provider string) string {
				t.Helper()
				d := t.TempDir()
				exposure := "exposure: {alpha.Submit: {audience: api, provider: " + provider + ", scheme: signed, policy: submit}}"
				config := decl + "postgres: true\n" + exposure + "\n"
				if target {
					config = strings.ReplaceAll(decl, "kind: domain\ndomain:", "kind: system\nsystem:") + "targets:\n- name: alpha\n  mode: postgres\n  " + exposure + "\n"
					write(t, d, "cmd/alpha/program.go", `package main
import ("github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
func options(entry.Flags)(bootstrap.Options,error){return bootstrap.Options{},nil}
`)
				} else {
					write(t, d, "contract/go.mod", strings.Replace(mod, "domain-alpha", "domain-alpha/contract", 1))
					write(t, d, assembly.APIFile, "version: 1\noperations: []\n")
				}
				write(t, d, ".appkit.yml", config)
				write(t, d, "go.mod", mod)
				if err := assembly.Generate(t.Context(), d, false); err != nil {
					t.Fatal(err)
				}
				return d
			}
			a := fixture("primary")
			var digest string
			for _, provider := range []string{"primary", "secondary", "replacement"} {
				r, err := Compare(ctx, a, fixture(provider))
				if err != nil {
					t.Fatal(err)
				}
				if provider == "primary" {
					if len(r.Changes) > 0 || r.Require("") != nil {
						t.Fatal("unchanged exposure requires review")
					}
					continue
				}
				if r.Require(digest) == nil || r.Require(r.Digest) != nil {
					t.Fatal("approval was reused")
				}
				digest = r.Digest
				changes := strings.Join(r.Changes, "\n")
				for sign, name := range map[string]string{"-": "primary", "+": provider} {
					want := sign + " 访问 HTTP " + key + ` audience="api" provider="` + name + `" scheme="signed" policy="submit"`
					if !strings.Contains(changes, want) {
						t.Fatalf("missing provider on %s in %s", want, changes)
					}
				}
			}
		})
	}
}

func TestExposurePresetReview(t *testing.T) {
	fixture := func(selected string) string {
		t.Helper()
		d := t.TempDir()
		config := strings.ReplaceAll(decl, "kind: domain\ndomain:", "kind: system\nsystem:") + "targets:\n"
		for _, name := range []string{"alpha", "north", "south"} {
			config += "- name: " + name + "\n  mode: postgres\n  exposure: {catalog.Read: {audience: api, provider: " + name + ", scheme: signed, policy: read}}\n"
			if name == "alpha" {
				config += "  exposurePresets: {region: " + selected + "}\n"
			}
			write(t, d, "cmd/"+name+"/program.go", `package main
import ("github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
func options(entry.Flags)(bootstrap.Options,error){return bootstrap.Options{},nil}
`)
		}
		write(t, d, ".appkit.yml", config)
		write(t, d, "go.mod", mod)
		if err := assembly.Generate(t.Context(), d, false); err != nil {
			t.Fatal(err)
		}
		return d
	}
	r, err := Compare(ctx, fixture("north"), fixture("south"))
	if err != nil {
		t.Fatal(err)
	}
	changes := strings.Join(r.Changes, "\n")
	if r.Require("") == nil || r.Require(r.Digest) != nil || !strings.Contains(changes, "- 访问 HTTP alpha/预设 region north") || !strings.Contains(changes, "+ 访问 HTTP alpha/预设 region south") {
		t.Fatal(changes)
	}
}

func TestActionMiddlewareReview(t *testing.T) {
	fixture := func(chain, rest string) string {
		d := t.TempDir()
		config := strings.ReplaceAll(decl, "kind: domain\ndomain:", "kind: system\nsystem:") + `targets:
- name: alpha
  mode: postgres
  http: ops
  session: {provider: sessions, policy: opsSession, permissions: ["alpha:read"]}
`
		write(t, d, ".appkit.yml", config)
		write(t, d, "go.mod", mod)
		write(t, d, "http/ops.appkit", `syntax = "v2"
 @server(auth: opsSession)
 service user {
  @middleware(First, Second) @handler alpha.Detail get /detail { id = principal.user_id }
  `+chain+` @handler alpha.Profile get /me { id = principal.user_id `+rest+` }
 }
`)
		write(t, d, "cmd/alpha/program.go", `package main
import ("github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
func options(entry.Flags,*targetMiddleware)(bootstrap.Options,error){return bootstrap.Options{},nil}
`)
		if err := assembly.Generate(t.Context(), d, false); err != nil {
			t.Fatal(err)
		}
		return d
	}
	base := fixture("@middleware(First, Second)", "")
	report, err := Compare(ctx, base, fixture("@middleware(First, Second)", "..."))
	if err != nil || report.Require("") == nil || !strings.Contains(strings.Join(report.Changes, "\n"), "infer=true") {
		t.Fatal(report, err)
	}
	for _, chain := range []string{"", "@middleware(Second, First)"} {
		report, err := Compare(ctx, base, fixture(chain, ""))
		if err != nil || report.Require("") == nil || !strings.Contains(strings.Join(report.Changes, "\n"), "middleware=First,Second") {
			t.Fatal(report, err)
		}
	}
}
