package viz

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/contracttest"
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
	pinEventFixture(t, host, producer, consumer)
	return
}

func eventRead(t *testing.T, dir, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func pinEventFixture(t *testing.T, host, producer, consumer string) {
	t.Helper()
	eventFile(t, host, "go.sum", "")
	cache := contracttest.New(t)
	for _, pin := range []struct{ domain, dir, version string }{{"catalog", producer, "v0.8.0"}, {"billing", consumer, "v0.7.0"}} {
		cache.Pin(t, host, "example.test/"+pin.domain+"/contract", pin.version, map[string]string{
			"contract.yaml": eventRead(t, pin.dir, "contract/contract.yaml"),
		})
	}
}

func TestEventInventory(t *testing.T) {
	host, producer, consumer := eventFixture(t)
	inv, err := ScanEvents(t.Context(), host, []string{producer, consumer})
	if err != nil {
		t.Fatal(err)
	}
	if inv.Host != "shop" || !slices.Equal(inv.Domains, []string{"billing", "catalog"}) || len(inv.Coverage) != 1 || !slices.Equal(inv.Coverage[0].EnabledSubscribers, []string{"billing.CreateInvoice"}) {
		t.Fatal(inv.Text())
	}
	if len(inv.Entries) != 3 || len(inv.Unknown) != 0 {
		t.Fatalf("unexpected inventory %+v", inv)
	}
	inbox, publish, schema := inv.Entries[0], inv.Entries[1], inv.Entries[2]
	if inbox.Kind != "inbox" || inbox.Version != "v0.7.0" || inbox.InboxID != "billing.catalog.item.created.v1" ||
		publish.Kind != "publish" || publish.Version != "v0.8.0" || publish.Operation != "CreateItem" || !strings.HasPrefix(publish.Source, "internal/catalog/usecase_createitem.go:") ||
		schema.Kind != "schema" || schema.Declaration != publish.Declaration || schema.Contract != "api" || schema.Format != 1 {
		t.Fatal(inv.Text())
	}
	for _, e := range inv.Entries {
		if e.Topic != "catalog.item.created.v1" || e.Target != "shop" || e.Workers != "enabled" || e.ContractEvidence != "verified" ||
			e.Published != "unknown" || e.Group != "unknown" || e.Registration != "unknown" || e.Consumed != "unknown" ||
			len(e.Fields) != 1 || e.Fields[0].Name != "id" || !e.Fields[0].Required || e.Fields[0].Type != "string" {
			t.Fatal(inv.Text())
		}
	}
	checkEventOrder(t, inv, host, consumer, producer)
}

func mustInventory(t *testing.T, host string, domains ...string) EventInventory {
	t.Helper()
	inv, err := ScanEvents(t.Context(), host, domains)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func checkEventOrder(t *testing.T, want EventInventory, host string, domains ...string) {
	t.Helper()
	got := mustInventory(t, host, domains...)
	a, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(got)
	if err != nil || !bytes.Equal(a, b) || want.Text() != got.Text() {
		t.Fatalf("unstable inventory %v\n%s\n%s", err, a, b)
	}
}

func TestEventInventoryPins(t *testing.T) {
	for _, tc := range []struct{ cause, want string }{
		{"replace", "unverified"}, {"exclude", "unverified"}, {"no-require", "unverified"},
		{"bad-sum", "unverified"}, {"no-archive", "unverified"}, {"no-declaration", "unverified"},
		{"wrong-domain", "mismatch"}, {"changed", "mismatch"}, {"extra-file", "mismatch"},
	} {
		t.Run(tc.cause, func(t *testing.T) {
			host, producer, consumer := eventFixture(t)
			mod := eventRead(t, host, "go.mod")
			switch tc.cause {
			case "replace":
				eventFile(t, host, "go.mod", mod+"replace example.test/catalog/contract => ../secret-value\n")
			case "exclude":
				eventFile(t, host, "go.mod", mod+"exclude example.test/catalog/contract v0.8.0\n")
			case "no-require":
				eventFile(t, host, "go.mod", strings.Replace(mod, "example.test/catalog/contract v0.8.0", "", 1))
			case "bad-sum":
				eventFile(t, host, "go.sum", strings.Replace(eventRead(t, host, "go.sum"), "h1:", "h1:fake", 1))
			case "no-archive":
				t.Setenv("APPKIT_CONTRACT_CACHE", t.TempDir())
			case "no-declaration", "extra-file":
				eventFile(t, host, "go.sum", "")
				files := map[string]string{}
				if tc.cause == "extra-file" {
					files["contract.yaml"] = eventRead(t, producer, "contract/contract.yaml")
					files["separate.appkit"] = "secret-value"
				}
				contracttest.Pin(t, host, "example.test/catalog/contract", "v0.8.0", files)
			case "wrong-domain":
				eventFile(t, producer, "contract/go.mod", "module example.test/another/contract\n")
			case "changed":
				eventFile(t, producer, "contract/contract.yaml", eventRead(t, producer, "contract/contract.yaml")+"\n# secret-value\n")
			}
			inv := mustInventory(t, host, producer, consumer)
			if len(inv.Entries) != 3 || len(inv.Unknown) == 0 || strings.Contains(inv.Text(), "secret-value") {
				t.Fatal(inv.Text())
			}
			for _, e := range inv.Entries {
				if e.Domain == "catalog" && e.ContractEvidence != tc.want {
					t.Fatal(inv.Text())
				}
			}
		})
	}
}

func TestEventInventoryPublisherEvidence(t *testing.T) {
	for _, tc := range []string{"reassigned", "conditional", "escaped", "shadow", "method", "receiver", "manual", "ambiguous", "foreign", "literal", "declaration-only"} {
		t.Run(tc, func(t *testing.T) {
			host, producer, consumer := eventFixture(t)
			const name = "internal/catalog/usecase_createitem.go"
			body := eventRead(t, producer, name)
			var prefix string
			switch tc {
			case "conditional":
				body = "//go:build optional\n\n" + body
			case "reassigned":
				prefix = "event=anotherEvent()\n"
			case "escaped":
				prefix = "inspect(&event)\n"
			case "shadow":
				prefix = "w:=fakeWriter{}\n"
			case "method":
				body = strings.Replace(body, "func createItem", "func (s *Another) createItem", 1)
			case "receiver":
				body = strings.Replace(body, "w CommandScope", "w Other", 1)
			case "foreign":
				body = strings.Replace(body, "example.test/catalog/contract/api", "example.test/other/contract/api", 1)
			case "manual", "literal":
				topic := "events.TopicItemCreated"
				if tc == "literal" {
					topic = `"catalog.item.created.v1"`
				}
				body = strings.Replace(body, `"context"`, `"context";"github.com/forgeplex/appkit"`, 1)
				body = strings.Replace(body, "w.Publish(ctx,event)", `w.Publish(ctx,appkit.Event{Topic:`+topic+`,Payload:[]byte("secret-value")})`, 1)
			case "ambiguous":
				eventFile(t, producer, "contract/extra/contract.yaml", `version: 1
package: extra
system: catalog
events:
  - {name: Other, topic: catalog.item.created.v1, fields: []}
`)
			case "declaration-only":
				body = "package catalog\n"
			}
			if tc == "shadow" {
				body = strings.Replace(body, "return CreateItemOutput{ID:in.ID}", "{"+prefix+"return CreateItemOutput{ID:in.ID}", 1) + "}\n"
			} else {
				body = strings.Replace(body, "return CreateItemOutput{ID:in.ID}", prefix+"return CreateItemOutput{ID:in.ID}", 1)
			}
			eventFile(t, producer, name, body)
			inv := mustInventory(t, host, producer, consumer)
			found := false
			for _, e := range inv.Entries {
				if e.Kind == "publish" {
					found = true
					if e.Fields != nil {
						t.Fatalf("unproven field set %+v", e)
					}
				}
				if e.Contract == "extra" && e.Fields == nil {
					t.Fatal("declared empty fields must not become null")
				}
			}
			raw, _ := json.Marshal(inv)
			if found != (tc == "manual" || tc == "literal" || tc == "ambiguous") || strings.Contains(inv.Text()+string(raw), "secret-value") || (tc != "declaration-only" && len(inv.Unknown) == 0) {
				t.Fatal(inv.Text())
			}
		})
	}
}

func TestEventInventoryTargets(t *testing.T) {
	host, producer, consumer := eventFixture(t)
	// The same Inbox on two targets is one logical subscriber. A second
	// consumer on the same topic must remain separately visible.
	shipping := t.TempDir()
	for _, name := range []string{".appkit.yml", "go.mod", "contract/go.mod", "contract/contract.yaml"} {
		body := strings.NewReplacer("billing", "shipping", "CreateInvoice", "ShipItem").Replace(eventRead(t, consumer, name))
		eventFile(t, shipping, name, body)
	}
	eventFile(t, host, "go.mod", eventRead(t, host, "go.mod")+"require example.test/shipping/contract v0.9.0\n")
	cache := contracttest.Cache(os.Getenv("APPKIT_CONTRACT_CACHE"))
	cache.Pin(t, host, "example.test/shipping/contract", "v0.9.0", map[string]string{"contract.yaml": eventRead(t, shipping, "contract/contract.yaml")})
	eventFile(t, host, ".appkit.yml", eventRead(t, host, ".appkit.yml")+`  - {path: example.test/shipping, postgres: true}
applications:
  worker: {}
  shop: {}
  offline: {}
  dynamic: {}
  helper: {}
  absent: {mode: command}
`)
	const program = `package main
import (
    "github.com/forgeplex/appkit"
    "github.com/forgeplex/appkit/bootstrap"
    "github.com/forgeplex/appkit/bootstrap/entry"
    c "example.test/catalog"
    b "example.test/billing"
    s "example.test/shipping"
)
func options(entry.Flags)(bootstrap.Options,error){
    return bootstrap.Options{Modules:func(d bootstrap.Deps)([]appkit.Module,error){
        return []appkit.Module{c.Module(c.Options{}), #consumers},nil
    }},nil
}
`
	for target, list := range map[string]string{
		"shop":    "b.Module(b.Options{DisableWorkers:false})",
		"worker":  "b.Module(b.Options{}), s.Module(s.Options{})",
		"offline": "b.Module(b.Options{DisableWorkers:true})",
		"dynamic": "b.Module(b.Options{DisableWorkers:disabled()})",
		"helper":  "b.Module(b.Options{})",
	} {
		body := strings.Replace(program, "#consumers", list, 1)
		if target == "shop" {
			body = strings.Replace(body, "c.Options{}", "c.Options{DisableWorkers:true}", 1)
		}
		if target == "helper" {
			body = strings.Replace(body, "func options", "func ignored", 1)
		}
		if target == "dynamic" {
			body += "\nfunc register(r *appkit.Registry){r.NamedConsumer(\"private-name\",\"catalog.item.created.v1\",handler)}\n"
		}
		eventFile(t, host, "cmd/"+target+"/program.go", body)
	}
	// A duplicate definition ignored by Go cannot override the effective
	// worker options. A platform-specific definition cannot prove a mount.
	inactive := strings.Replace(program, "#consumers", "b.Module(b.Options{})", 1)
	eventFile(t, host, "cmd/shop/_ignored.go", inactive)
	eventFile(t, host, "cmd/helper/options_linux.go", inactive)
	inv := mustInventory(t, host, producer, shipping, consumer)
	if findings, err := CheckEventPolicy(inv, []byte(policyLocal), time.Now()); err != nil || len(findings) > 0 {
		t.Fatal(findings, err, inv.Text())
	}
	checkEventOrder(t, inv, host, consumer, producer, shipping)
	if len(inv.Targets) != 6 || len(inv.Coverage) != 6 || len(inv.Unknown) == 0 || strings.Contains(inv.Text(), "private-name") {
		t.Fatal(inv.Text())
	}
	for _, c := range inv.Coverage {
		var want []string
		switch c.Target {
		case "worker":
			want = []string{"billing.CreateInvoice", "shipping.ShipItem"}
		case "shop":
			want = []string{"billing.CreateInvoice"}
		}
		if c.EnabledSubscribers == nil || !slices.Equal(c.EnabledSubscribers, want) {
			t.Fatal(inv.Text())
		}
	}
	var dynamic int
	for _, e := range inv.Entries {
		switch e.Kind {
		case "inbox":
			state := "unknown"
			switch e.Target {
			case "worker":
				state = "enabled"
			case "shop", "offline", "dynamic":
				state = "unmounted"
				if e.Domain == "billing" {
					state = map[string]string{"shop": "enabled", "offline": "disabled", "dynamic": "unknown"}[e.Target]
				}
			}
			if e.Workers != state || e.Group != "unknown" || e.ContractEvidence != "verified" || e.Version != map[string]string{"billing": "v0.7.0", "shipping": "v0.9.0"}[e.Domain] || e.InboxID != e.Domain+"."+e.Topic {
				t.Fatal(inv.Text())
			}
		case "dynamic":
			dynamic++
			if e.Topic != "catalog.item.created.v1" || e.Group != "unknown" || e.Target != "dynamic" || e.Registration != "unknown" {
				t.Fatal(inv.Text())
			}
		}
	}
	if dynamic != 1 {
		t.Fatal(inv.Text())
	}

	// Tasks filter generated Consumers by topic, independently of the
	// operation name. Neither selecting an inactive module nor selecting
	// a task in a dynamic program is proof of an active subscription.
	const inbox = "billing.catalog.item.created.v1"
	eventFile(t, host, ".appkit.yml", strings.NewReplacer(
		"worker: {}", "worker: {tasks: ["+inbox+"]}",
		"shop: {}", "shop: {tasks: []}",
		"offline: {}", "offline: {tasks: ["+inbox+"]}",
		"dynamic: {}", "dynamic: {tasks: ["+inbox+"]}",
	).Replace(eventRead(t, host, ".appkit.yml")))
	filtered := mustInventory(t, host, producer, shipping, consumer)
	if len(filtered.Coverage) != len(inv.Coverage) {
		t.Fatal(filtered.Text())
	}
	for _, c := range filtered.Coverage {
		var want []string
		if c.Target == "worker" {
			want = []string{"billing.CreateInvoice"}
		}
		if !slices.Equal(c.EnabledSubscribers, want) {
			t.Fatal(filtered.Text())
		}
	}
	for _, e := range filtered.Entries {
		if e.Kind != "inbox" {
			continue
		}
		if e.Target == "shop" && e.Domain == "billing" || e.Target == "worker" && e.Domain == "shipping" {
			if e.Workers != "disabled" || e.WorkerSource != ".appkit.yml applications."+e.Target+".tasks" {
				t.Fatal(e)
			}
		}
	}
}

func TestEventInventoryScope(t *testing.T) {
	host, producer, consumer := eventFixture(t)
	inv := mustInventory(t, host, producer)
	if len(inv.Coverage) != 1 || len(inv.Coverage[0].EnabledSubscribers) != 0 || !strings.Contains(inv.Text(), "domain checkout not supplied") || !strings.Contains(inv.Text(), "enabledSubscribers=[]") {
		t.Fatal(inv.Text())
	}
	if _, err := ScanEvents(t.Context(), host, []string{consumer, consumer}); err == nil {
		t.Fatal("duplicate consumer checkout")
	}
	eventFile(t, host, ".appkit.yml", strings.Replace(eventRead(t, host, ".appkit.yml"), "  - {path: example.test/billing, postgres: true}", "", 1))
	inv = mustInventory(t, host, producer, consumer)
	if inv.Entries[0].Workers != "unmounted" || len(inv.Coverage[0].EnabledSubscribers) != 0 {
		t.Fatal(inv.Text())
	}
}

func TestEventInventoryDSL(t *testing.T) {
	host, producer, consumer := eventFixture(t)
	if err := os.Remove(filepath.Join(producer, "contract/contract.yaml")); err != nil {
		t.Fatal(err)
	}
	source := `syntax = "v2"
domain catalog
permission create "新建"
type Key struct { ID string }

type Service interface { @permission(create)
@command CreateItem(Key) (Key, error) }

event ItemCreated "catalog.item.created.v1" {id "string" required}
`
	eventFile(t, producer, "contract/catalog.appkit", source)
	eventFile(t, host, "go.sum", "")
	contracttest.Pin(t, host, "example.test/catalog/contract", "v0.8.0", map[string]string{"catalog.appkit": source})
	inv := mustInventory(t, host, producer, consumer)
	if len(inv.Entries) != 3 || inv.Entries[1].ContractEvidence != "verified" || inv.Entries[1].Declaration != "contract/catalog.appkit:9" {
		t.Fatal(inv.Text())
	}
}

func TestLocalServiceEventSources(t *testing.T) {
	host, producer, consumer := eventFixture(t)
	for dir, src := range map[string]string{
		producer: `syntax="v2"
 domain catalog
 type Key struct { ID string }
 type Service interface { @permission(create) @command CreateItem(Key) (Key,error) }
 service catalog { @handler CreateItem post /catalog/v1/items }
 event ItemCreated "catalog.item.created.v1" { id "string" required }
`,
		consumer: `syntax="v2"
 domain billing
 type Key struct { ID string }
 type Service interface { @permission(create) @inbox("catalog.item.created.v1") @command CreateInvoice(Key) (Key,error) }
 service billing { @handler CreateInvoice post /billing/v1/invoices }
`,
	} {
		domain := "catalog"
		if dir == consumer {
			domain = "billing"
		}
		if err := os.Remove(filepath.Join(dir, assembly.APIFile)); err != nil {
			t.Fatal(err)
		}
		eventFile(t, dir, "contract/"+domain+".appkit", src)
		if err := assembly.Generate(t.Context(), dir, false); err != nil {
			t.Fatal(err)
		}
	}
	inv := mustInventory(t, host, producer, consumer)
	if len(inv.Entries) != 3 {
		t.Fatal(inv.Text())
	}
	for _, row := range inv.Entries {
		if row.ContractEvidence == "verified" || !strings.HasPrefix(row.Declaration, "contract/"+row.Domain+".appkit") {
			t.Fatal("stale pin or source", row)
		}
		if row.Kind == "inbox" && row.Source != row.Declaration {
			t.Fatal(row)
		}
	}
}
