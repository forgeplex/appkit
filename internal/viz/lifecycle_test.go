package viz

import (
	"github.com/forgeplex/appkit/internal/assembly"
	"os"
	"path/filepath"
	"testing"
)

func TestLifecycleSnapshotDrift(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "catalog")
	const base = "internal/catalog/aggregate/item/"
	put := func(path, body string) {
		name := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put(".appkit.yml", "version: 2\nkind: domain\ndomain: catalog\nmodule: example.org/catalog\npostgres: true\n")
	put("contract/contract.yaml", "version: 1\noperations: []\n")
	put(base+"aggregate.go", `package item
 type Aggregate interface{sealed()}
 type item struct{state lifecycle}
 func(*item)sealed(){}
 func New()(Aggregate,error){return &item{initialLifecycle()},nil}
 func Restore()(Aggregate,error){return New()}
 type guardFacts struct{paid bool}
 func guardPaid(f guardFacts)bool{return f.paid}`)
	put(base+"state.yaml", `axes: [{name: Order, initial: Open, codes: [Open, Done]}]
steps: [{action: Finish, guard: Paid, from: [Open], to: [Done]}]`)
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	read := func() LifecycleInfo {
		snap, err := ScanWorkspace(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Repos) != 1 || len(snap.Repos[0].Lifecycles) != 1 {
			t.Fatal(snap.Repos)
		}
		return snap.Repos[0].Lifecycles[0]
	}
	if l := read(); len(l.Gaps) != 0 || len(l.Edges) != 1 || l.Edges[0] != "Open → Done · Finish [Paid]" {
		t.Fatal(l)
	}
	put(base+"lifecycle.gen_test.go", "package item")
	if l := read(); len(l.Gaps) != 1 || l.Gaps[0] != "lifecycle.gen_test.go" {
		t.Fatal(l)
	}
}
