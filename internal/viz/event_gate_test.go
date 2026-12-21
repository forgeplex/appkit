package viz

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
