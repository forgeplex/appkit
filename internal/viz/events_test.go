package viz

import (
	"os"
	"path/filepath"
	"testing"
)

func eventFile(t *testing.T, dir, name, content string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// Each checkout has its own module. No lookup or compilation is required
// for either the inventory or the independent policy check.
func eventFixture(t *testing.T) (host, producer, consumer string) {
	t.Helper()
	host, producer, consumer = t.TempDir(), t.TempDir(), t.TempDir()
	eventFile(t, host, ".appkit.yml", `version: 2
kind: system
system: shop
module: example.test/shop
modules:
  - {path: example.test/catalog, postgres: true}
  - {path: example.test/billing, postgres: true}
`)
	eventFile(t, host, "go.mod", `module example.test/shop

go 1.27

require (
    example.test/catalog/contract v0.8.0
    example.test/billing/contract v0.7.0
)
`)
	for name, dir := range map[string]string{"catalog": producer, "billing": consumer} {
		eventFile(t, dir, ".appkit.yml", "version: 2\nkind: domain\ndomain: "+name+"\nmodule: example.test/"+name+"\npostgres: true\n")
		eventFile(t, dir, "go.mod", "module example.test/"+name+"\n")
		eventFile(t, dir, "contract/go.mod", "module example.test/"+name+"/contract\n")
	}
	eventFile(t, producer, "contract/contract.yaml", `version: 1
operations:
  - name: CreateItem
    resource: catalog/v1/items
    action: create
    input: {id: body.id}
    output: [id]
    permission: catalog:create
events:
  - name: ItemCreated
    topic: catalog.item.created.v1
    fields: [{name: id, type: string, required: true}]
`)
	eventFile(t, producer, "internal/catalog/usecase_createitem.go", `package catalog

import (
    "context"
    events "example.test/catalog/contract/api"
)

func createItem(ctx context.Context,w CommandScope,in CreateItemInput)(CreateItemOutput,error){
    event, err := (events.ItemCreated{ID: in.ID}).Event()
    if err != nil {return CreateItemOutput{},err}
    return CreateItemOutput{ID:in.ID}, w.Publish(ctx,event)
}
`)
	eventFile(t, consumer, "contract/contract.yaml", `version: 1
operations:
  - name: CreateInvoice
    resource: billing/v1/invoices
    action: create
    input: {id: body.id}
    output: [id]
    permission: billing:create
    inbox: catalog.item.created.v1
`)
	return
}

func TestEventInventory(t *testing.T) {
	host, producer, consumer := eventFixture(t)
	inv, err := ScanEvents(t.Context(), host, []string{producer, consumer})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(inv.Text())
	if len(inv.Entries) != 3 || len(inv.Unknown) != 0 {
		t.Fatalf("unexpected inventory %+v", inv)
	}
}
