package viz

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/contracttest"
)

// Exercise all three opt-ins on the same checkout. The projects here are
// source snapshots, so only AK021 and the event gate are evaluated. Building
// the generated bindings is covered in internal/acceptance.
func TestCombinedEventPolicy(t *testing.T) {
	host, producer, consumer := eventFixture(t)
	const project = ".appkit.yml"
	const api = "contract/contract.yaml"
	const source = "internal/catalog/errors.go"
	original := eventRead(t, producer, project)
	combined := original + `errorCodes: strict
contracts: example.test/shared
packages:
  - path: example.test/shared/stock
    consumes: [{type: Service, field: Stock, methods: [Lookup]}]
`
	eventFile(t, producer, api, eventRead(t, producer, api)+"\nerrors:\n  - {code: SAMPLE_PRESENT, status: 409, message: conflict}\n")
	pinEventFixture(t, host, producer, consumer)
	eventFile(t, producer, "go.mod", eventRead(t, producer, "go.mod")+"require example.test/shared v0.1.0\n")
	contracttest.Cache(os.Getenv("APPKIT_CONTRACT_CACHE")).Pin(t, producer, "example.test/shared", "v0.1.0", map[string]string{
		"stock/service.go": "package stock\nimport \"context\"\ntype Service interface { Lookup(context.Context) error; Extra(context.Context) error }\n",
	})
	checkCode := func(want int) {
		t.Helper()
		blocking, err := archcheck.Run(producer)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, v := range blocking {
			if v.RuleID == archcheck.ErrorCodes {
				if v.File != source || v.ErrorCode == nil || v.ErrorCode.Kind != "status_mismatch" {
					t.Fatal(v)
				}
				n++
			}
		}
		if n != want {
			t.Fatalf("wanted %d AK021 violations, got %v", want, blocking)
		}
	}
	scan := func() (EventInventory, error) { return ScanEvents(t.Context(), host, []string{producer, consumer}) }
	const bad = "package catalog\nimport \"github.com/forgeplex/appkit/apperr\"\nfunc problem() error{return apperr.New(\"SAMPLE_PRESENT\", 400, \"sample\")}\n"
	eventFile(t, producer, source, bad)
	checkCode(0)
	eventFile(t, producer, project, strings.Replace(combined, "Lookup", "Removed", 1))
	if _, err := scan(); err == nil {
		t.Fatal("missing consumer method accepted")
	}
	eventFile(t, producer, project, combined)
	checkCode(1)
	eventFile(t, producer, source, strings.Replace(bad, "400", "409", 1))
	checkCode(0)
	inv, err := scan()
	if err != nil {
		t.Fatal(err)
	}
	if fs, err := CheckEventPolicy(inv, []byte(strings.Replace(policyLocal, "CreateInvoice", "Absent", 1)), time.Now()); err != nil || len(fs) != 1 || fs[0].Kind != "subscriber_missing" {
		t.Fatal(fs, err)
	}
	if fs, err := CheckEventPolicy(inv, []byte(policyLocal), time.Now()); err != nil || len(fs) != 0 {
		t.Fatal(fs, err)
	}
	eventFile(t, producer, project, original)
	eventFile(t, producer, source, bad)
	checkCode(0)
	if restored, err := scan(); err != nil || restored.Text() != inv.Text() {
		t.Fatal(err, restored.Text())
	}
}

func TestEventGateOnProject(t *testing.T) {
	host, producer, consumer := eventFixture(t)
	const contract = "contract/contract.yaml"
	source := func(root string) string {
		data, err := os.ReadFile(filepath.Join(root, contract))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	p, c := source(producer), source(consumer)
	test := func(sent, received, expected string) {
		t.Helper()
		eventFile(t, producer, contract, sent)
		eventFile(t, consumer, contract, received)
		pinEventFixture(t, host, producer, consumer)
		inventory, err := ScanEvents(t.Context(), host, []string{consumer, producer})
		if err != nil {
			t.Fatal(err)
		}
		findings, err := CheckEventPolicy(inventory, []byte(policyLocal), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if expected == "" {
			if len(findings) != 0 {
				t.Fatal(inventory.Text(), findings)
			}
		} else if len(findings) != 1 || findings[0].Kind != expected {
			t.Fatal(expected, inventory.Text(), findings)
		}
		if source(producer) != sent || source(consumer) != received {
			t.Fatal("modified contract")
		}
	}
	test(p, c, "")
	// Keep the checked-out declaration compatible but change its bytes.
	// Without the pin there would be no field-level difference to catch.
	eventFile(t, consumer, contract, c+"\n")
	inv, err := ScanEvents(t.Context(), host, []string{producer, consumer})
	if err != nil {
		t.Fatal(err)
	}
	fs, err := CheckEventPolicy(inv, []byte(policyLocal), time.Now())
	if err != nil || len(fs) != 1 || fs[0].Kind != "subscriber_snapshot_mismatch" {
		t.Fatal(fs, err)
	}
	test(p, strings.Replace(c, "    inbox: catalog.item.created.v1\n", "", 1), "subscriber_missing")
	test(strings.Replace(p, "type: string, required: true", "type: bool", 1), c, "field_type")
	test(strings.Replace(p, "required: true", "required: false", 1), c, "field_optional")
	test(strings.Replace(p, "required: true}]", "required: true}, {name: label, type: string}]", 1), c, "field_extra")
	test(p, c, "")
}
