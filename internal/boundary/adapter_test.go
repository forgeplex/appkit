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
		write(t, dir, ".appkit.yml", strings.Replace(decl, "kind: domain\ndomain:", "kind: system\nsystem:", 1)+"targets:\n- name: alpha\n  mode: postgres\n  handlers: [{adapter: internal/web, module: web}]\nadapters:\n  transport: [internal/web]\n")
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
