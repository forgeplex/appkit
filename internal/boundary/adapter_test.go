package boundary

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
)

func TestAdapterAccessAndSchemaReview(t *testing.T) {
	fixture := func(access, extra string) string {
		t.Helper()
		dir := t.TempDir()
		write(t, dir, ".appkit.yml", strings.Replace(decl, "kind: domain\ndomain:", "kind: system\nsystem:", 1)+`applications:
  alpha:
    http:
      default: {services: [internal/web]}
adapters:
  transport: [internal/web]
`)
		write(t, dir, "go.mod", mod)
		write(t, dir, "internal/web/web.go", "package web\ntype Handler struct{}\nfunc NewHandler()*Handler{return &Handler{}}")
		write(t, dir, "cmd/alpha/program.go", `package main
import ("github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
func options(entry.Flags)(bootstrap.Options,error){return bootstrap.Options{},nil}
`)
		write(t, dir, "http/store.appkit", `syntax="v2"
type View struct { Label string `+extra+` }
@server(adapter:"internal/web") service Shop {
 `+access+` @handler Read get /items returns (View)
}`)
		if err := assembly.Generate(t.Context(), dir, false); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	for _, category := range []string{"public", "authenticated"} {
		a := fixture("@"+category, "")
		permission := fixture(`@permission("`+category+`")`, "")
		schema := fixture("@"+category, "Note *string")
		unchanged := fixture("@"+category, "")
		prev := ""
		for _, b := range []string{permission, schema, unchanged} {
			r, err := Compare(ctx, a, b)
			if err != nil {
				t.Fatal(err)
			}
			if b == unchanged {
				if len(r.Changes) != 0 {
					t.Fatal(r.Changes)
				}
				continue
			}
			if len(r.Changes) != 2 || r.Require(prev) == nil || r.Require(r.Digest) != nil {
				t.Fatal(r.Changes)
			}
			if b == permission && !strings.Contains(strings.Join(r.Changes, "\n"), "permission "+category) {
				t.Fatal(r.Changes)
			}
			prev = r.Digest
		}
	}
}

func TestApplicationListenersAndTaskSelectionsRequireReview(t *testing.T) {
	fixture := func(entries, tasks string) string {
		t.Helper()
		dir := t.TempDir()
		config := strings.Replace(decl, "kind: domain\ndomain:", "kind: system\nsystem:", 1) +
			"applications:\n  alpha:\n    http: {" + entries + "}\n"
		if tasks != "" {
			config += "    tasks: " + tasks + "\n"
		}
		write(t, dir, ".appkit.yml", config+"adapters: {transport: [internal/web]}\n")
		write(t, dir, "go.mod", mod)
		write(t, dir, "internal/web/web.go", "package web\ntype Handler struct{}\nfunc NewHandler()*Handler{return &Handler{}}")
		write(t, dir, "cmd/alpha/program.go", `package main
import ("github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
func options(entry.Flags)(bootstrap.Options,error){return bootstrap.Options{},nil}
`)
		write(t, dir, "http/store.appkit", `syntax="v2"
@server(adapter:"internal/web") service Shop {
 @authenticated @handler Read get /items
}`)
		if err := assembly.Generate(t.Context(), dir, false); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	const first = "default: {services: [internal/web]}"
	const second = "portal: {services: [internal/web]}"
	const both = first + ", " + second
	base := fixture(first, "")
	dual := fixture(both, "")
	if report, err := Compare(ctx, dual, fixture(second+", "+first, "")); err != nil || len(report.Changes) != 0 {
		t.Fatalf("mapping order changed policy: %v %v", report.Changes, err)
	}
	var previous string
	for _, tc := range []struct{ candidate, evidence string }{
		{dual, `HTTP alpha handler 1 internal/web module="web" surface="portal"`},
		{fixture("default: {services: [{service: internal/web, module: catalog}]}", ""), `module="catalog" surface=""`},
		{fixture(first, "[]"), "Application alpha tasks"},
		{fixture(first, "[payment.Consumer]"), "Application alpha tasks payment.Consumer"},
		{fixture(first, "[payment.worker-1]"), "Application alpha tasks payment.worker-1"},
	} {
		report, err := Compare(ctx, base, tc.candidate)
		changes := strings.Join(report.Changes, "\n")
		if err != nil || report.Require(previous) == nil || report.Require(report.Digest) != nil ||
			!strings.Contains(changes, ".appkit.yml applications") || !strings.Contains(changes, tc.evidence) {
			t.Fatalf("unreviewed application change: %v %s", err, changes)
		}
		previous = report.Digest
	}
	// Omitting a selection re-enables the module defaults. Dropping a
	// listener also changes the declaration even when access rows shrink.
	for _, other := range []string{dual, fixture(first, "[]"), fixture(first, "[payment.Consumer]")} {
		report, err := Compare(ctx, other, base)
		if err != nil || report.Require("") == nil || !strings.Contains(strings.Join(report.Changes, "\n"), ".appkit.yml applications") {
			t.Fatalf("lost removal evidence: %v %v", report.Changes, err)
		}
	}
}
