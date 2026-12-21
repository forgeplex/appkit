package acceptance

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/contracttest"
	"github.com/forgeplex/appkit/internal/viz"
)

// TestManagedCrossDomainEvent bridges the read-only inventory and two real,
// independently generated domain modules mounted in a third Go module.
func TestManagedCrossDomainEvent(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	w := newWorkspace(t)
	host := w.project(t, "shop", true, false)
	catalog := w.project(t, "catalog", false, true)
	billing := w.project(t, "billing", false, true)
	write(t, filepath.Join(catalog, assembly.APIFile), []byte(`version: 1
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
`))
	write(t, filepath.Join(catalog, "internal/catalog/usecase_createitem.go"), []byte(`package catalog
import("context"; events "example.test/catalog/contract/api")
func (*Service) AuthorizeCreateItem(context.Context, CreateItemInput)error{return nil}
func createItem(ctx context.Context,w CommandScope,in CreateItemInput)(CreateItemOutput,error){
    evt,err:=(events.ItemCreated{ID:in.ID}).Event()
    if err!=nil{return CreateItemOutput{},err}
    return CreateItemOutput{ID:in.ID}, w.Publish(ctx,evt)
}
`))
	write(t, filepath.Join(billing, assembly.APIFile), []byte(`version: 1
operations:
  - name: CreateInvoice
    resource: billing/v1/invoices
    action: create
    input: {id: body.id}
    output: [id]
    permission: billing:create
    inbox: catalog.item.created.v1
`))
	write(t, filepath.Join(billing, "internal/billing/usecase_createinvoice.go"), []byte(`package billing
import "context"
func (*Service) AuthorizeCreateInvoice(context.Context, CreateInvoiceInput)error{return nil}
func createInvoice(ctx context.Context,w CommandScope,in CreateInvoiceInput)(CreateInvoiceOutput,error){
    return CreateInvoiceOutput{ID:in.ID}, w.Record(ctx,in.ID)
}
`))
	store := filepath.Join(billing, "internal/billing/store.go")
	write(t, store, []byte(strings.Replace(string(read(t, store)), "type Writes interface {", "type Writes interface {\nRecord(context.Context,string)error", 1)))
	// No business uniqueness or ON CONFLICT: a second invocation is visible.
	write(t, filepath.Join(billing, "db/migrations/0002_receipts.sql"), []byte("CREATE TABLE billing.receipts (item_id text NOT NULL);\n"))
	write(t, filepath.Join(billing, "internal/postgres/receipt.go"), []byte(`package postgres
import "context"
func(w *Writer)Record(ctx context.Context,id string)error{
    _,err:=w.db.Exec(ctx,"INSERT INTO billing.receipts(item_id) VALUES ($1)",id)
    return err
}
`))
	cache := contracttest.New(t)
	for _, d := range []struct{ name, dir, version string }{{"catalog", catalog, "v0.8.0"}, {"billing", billing, "v0.7.0"}} {
		if err := assembly.Generate(t.Context(), d.dir, false); err != nil {
			t.Fatal(err)
		}
		w.link(t, host, d.name, d.dir)
		path := "example.test/" + d.name + "/contract"
		w.goOK(t, host, nil, "mod", "edit", "-require="+path+"@"+d.version)
		files := map[string]string{}
		root := filepath.Join(d.dir, "contract")
		err := fs.WalkDir(os.DirFS(root), ".", func(name string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				files[name] = string(read(t, filepath.Join(root, name)))
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		cache.Pin(t, host, path, d.version, files)
	}
	declare(t, host, func(body string) string {
		return strings.Replace(body, "modules: []", "modules: [{path: example.test/catalog, postgres: true}, {path: example.test/billing, postgres: true}]", 1)
	})
	write(t, filepath.Join(host, "cmd/shop/event_test.go"), render(t, "cross_domain_event_test.go.tmpl", nil))
	inv, err := viz.ScanEvents(t.Context(), host, []string{billing, catalog})
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Unknown) != 0 || len(inv.Entries) != 3 || inv.Entries[0].Subscriber != "billing.CreateInvoice" ||
		inv.Entries[1].Operation != "CreateItem" || inv.Entries[1].Kind != "publish" {
		t.Fatal(inv.Text())
	}
	const required = `version: 1
host: shop
requirements:
  - target: shop
    producer: catalog
    topic: catalog.item.created.v1
    version: v0.8.0
    subscribers: [{name: billing.CreateInvoice, version: v0.7.0}]
`
	if findings, err := viz.CheckEventPolicy(inv, []byte(required), time.Now()); err != nil || len(findings) != 0 {
		t.Fatal(findings, err, inv.Text())
	}
	// Use those same local files in a separate build graph, without changing
	// the measured host pins or materializing synthetic versions in the user cache.
	write(t, filepath.Join(host, "build.mod"), read(t, filepath.Join(host, "go.mod")))
	write(t, filepath.Join(host, "build.sum"), read(t, filepath.Join(host, "go.sum")))
	w.goOK(t, host, nil, "mod", "edit", "-modfile=build.mod", "-replace=example.test/catalog/contract="+filepath.Join(catalog, "contract"), "-replace=example.test/billing/contract="+filepath.Join(billing, "contract"))
	w.goOK(t, host, nil, "mod", "tidy", "-modfile=build.mod")
	output := w.goOK(t, host, nil, "test", "-modfile=build.mod", "-mod=readonly", "-count=1", "-v", "-run", "^TestDelivery$", "./cmd/shop")
	if !strings.Contains(string(output), "committed delivery and replay verified") {
		t.Fatal(string(output))
	}
	t.Log("catalog -> billing: one published event, one Inbox receipt and one business effect after replay")
}
