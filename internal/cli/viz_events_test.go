package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/viz"
	"github.com/forgeplex/appkit/internal/workspace"
)

func TestVizEvents(t *testing.T) {
	host := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		name := filepath.Join(host, rel)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".appkit.yml", `version: 2
kind: system
system: shop
module: example.test/shop
modules:
  - {path: example.test/catalog, postgres: true}
  - {path: example.test/billing, postgres: true}
`)
	for _, domain := range []string{"catalog", "billing"} {
		write(domain+"/.appkit.yml", "version: 2\nkind: domain\ndomain: "+domain+"\nmodule: example.test/"+domain+"\npostgres: true\n")
	}
	write("catalog/contract/contract.yaml", `version: 1
operations:
  - name: CreateOrder
    resource: catalog/v1/orders
    action: create
    input: {id: body.id}
    output: [id]
    permission: catalog:create
events:
  - {name: OrderPlaced, topic: catalog.order.placed.v1}
`)
	write("billing/contract/contract.yaml", `version: 1
operations:
  - name: CreateInvoice
    resource: billing/v1/invoices
    action: create
    input: {id: body.id}
    output: [id]
    permission: billing:create
    inbox: catalog.order.placed.v1
`)
	snapshot := func() string {
		t.Helper()
		s, err := workspace.Capture(host, []string{".appkit.yml", "go.mod", "go.sum", "billing/.appkit.yml", "billing/contract/contract.yaml", "catalog/.appkit.yml", "catalog/contract/contract.yaml"})
		if err != nil {
			t.Fatal(err)
		}
		return s.Digest()
	}
	before := snapshot()
	base := []string{"-events", "-root", host, "-domain", filepath.Join(host, "catalog"), "-domain", filepath.Join(host, "billing")}
	run := func(extra ...string) string {
		t.Helper()
		out, err := os.CreateTemp(t.TempDir(), "output")
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		previous := os.Stdout
		defer func() { os.Stdout = previous }()
		os.Stdout = out
		if err := runViz(append(base, extra...)); err != nil {
			raw, _ := os.ReadFile(out.Name())
			t.Fatalf("%v %s", err, raw)
		}
		raw, err := os.ReadFile(out.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	var inv viz.EventInventory
	if err := json.Unmarshal([]byte(run("-json")), &inv); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(inv.Domains, []string{"billing", "catalog"}) || len(inv.Entries) != 2 || len(inv.Unknown) == 0 || !strings.Contains(inv.Text(), "enabledSubscribers=[billing.CreateInvoice]") || run() != inv.Text() || snapshot() != before {
		t.Fatal(inv.Text())
	}
	for _, args := range [][]string{{"-events"}, append(base, "-lint"), append(base, "-explain", "billing.CreateInvoice"), append(base, "unexpected"), append(base, "-addr", "localhost:0")} {
		if err := runViz(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
