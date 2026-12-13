package acceptance

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
)

func TestOperationContract(t *testing.T) {
	p := &manifest.Project{Kind: "domain", Domain: "catalog", Module: "example.test/catalog", Postgres: true}
	source := readItem + createItem + `errors:
  - {code: ITEM_MISSING, status: 404, message: missing}
events:
  - name: ItemAdded
    topic: catalog.item.added
    fields: [{name: title, type: string}]
`
	if _, err := assembly.Render(p, []byte(source)); err != nil {
		t.Fatal(err)
	}
	w := newWorkspace(t)
	input := filepath.Join(w.contracts, "contract.yaml")
	out := filepath.Join(w.contracts, "api")
	write(t, input, []byte(source))
	if err := gen.Contract(input, out); err != nil {
		t.Fatal(err)
	}
	if err := gen.CheckContract(input, out); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"service.gen.go": "type Service interface", "client.gen.go": "/rpc/catalog/GetItem",
		"server.gen.go": "/rpc/catalog/CreateItem", "openapi.yaml": "/rpc/catalog/CreateItem",
		"contract_events.gen.go": "ItemAdded", "contract_errors.gen.go": "ErrItemMissing",
	} {
		if !bytes.Contains(read(t, filepath.Join(out, file)), []byte(want)) {
			t.Errorf("%s missing %s", file, want)
		}
	}
	write(t, filepath.Join(out, "binding_test.go"), render(t, "operation_rpc_test.go.tmpl", nil))
	logs := w.goOK(t, w.contracts, nil, "test", "-v", "-count=1", "-mod=mod", "./...")
	for _, binding := range []string{"local", "https"} {
		if !bytes.Contains(logs, []byte("PASS: TestOperationBindings/"+binding+" ")) {
			t.Fatalf("missing %s execution: %s", binding, logs)
		}
	}
	for _, bad := range []string{source + "methods: []\n", strings.Replace(source, "kind: query", "kind: command", 1), strings.Replace(source, "status: 404", "status: 201", 1)} {
		if _, err := assembly.Render(p, []byte(bad)); err == nil {
			t.Error("accepted invalid application")
		}
		if _, err := gen.RenderContractSource("contract.yaml", []byte(bad)); err == nil {
			t.Error("accepted invalid contract")
		}
	}
}
