package acceptance

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	files "github.com/forgeplex/appkit/internal/workspace"
)

func TestUseCaseStarter(t *testing.T) {
	w := newWorkspace(t)
	for _, name := range []string{"GetItem", "CreateItem", "DispatchRecall"} {
		t.Run(name, func(t *testing.T) {
			writeOp := name == "CreateItem"
			dispatch := name == "DispatchRecall"
			dir := w.scaffoldProject(t, "catalog", false, writeOp || dispatch, dispatch)
			api := readItem
			if writeOp {
				api = "version: 1\noperations:\n" + createItem
			}
			if dispatch {
				api = `version: 1
operations:
  - name: DispatchRecall
    resource: catalog/v1/recalls
    action: dispatch
    permission: catalog:manage
    confirmation: recall
    input: {shipment: body.shipment}
    output: [receipt]
    rules: {shipment: {max_length: 32}, receipt: {max_length: 128}}
`
			}
			write(t, filepath.Join(dir, assembly.APIFile), []byte(api))
			if _, err := assembly.PlanAdd(t.Context(), dir, "Missing"); err == nil {
				t.Fatal("undeclared operation accepted")
			}
			plan, err := assembly.PlanAdd(t.Context(), dir, name)
			if err != nil {
				t.Fatal(err)
			}
			base := filepath.Join(dir, assembly.UseCase{Name: name}.Base("catalog"))
			if _, err := os.Stat(base + ".go"); !os.IsNotExist(err) {
				t.Fatal("plan wrote implementation")
			}
			if _, err := files.Apply(t.Context(), dir, plan); err != nil {
				t.Fatal(err)
			}
			if _, err := assembly.PlanAdd(t.Context(), dir, name); err == nil {
				t.Fatal("replaced user implementation")
			}
			w.goOK(t, dir, nil, "mod", "tidy")
			w.goOK(t, dir, nil, "build", "-mod=readonly", "./...")
			out, err := w.goCommand(t, dir, nil, "test", "-mod=readonly", "-run", "^Test"+name+"$", "./internal/catalog")
			if err == nil || !bytes.Contains(out, []byte("replace with a business assertion")) {
				t.Fatalf("missing failing starter test: %v %s", err, out)
			}
		})
	}
}
