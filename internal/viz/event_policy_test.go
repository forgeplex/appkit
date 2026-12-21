package viz

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/gen"
)

const policyHeader = `version: 1
host: shop
requirements:
  - target: shop
    producer: catalog
    topic: catalog.item.created.v1
    version: v0.8.0
`
const policyLocal = policyHeader + "    subscribers: [{name: billing.CreateInvoice, version: v0.7.0}]\n"

func TestEventRequirements(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	state := func() EventInventory {
		fields := []gen.EventField{{Name: "id", Type: "string", WireType: "string", Required: true}}
		return EventInventory{Host: "shop", Domains: []string{"catalog", "billing"}, Targets: []string{"shop"}, Entries: []EventEntry{
			{Target: "shop", Domain: "catalog", Topic: "catalog.item.created.v1", Kind: "publish", Source: "catalog.go:23", Declaration: "contract.yaml:7", Workers: "enabled", ContractEvidence: "verified", Fields: fields, Version: "v0.8.0"},
			{Target: "shop", Domain: "billing", Topic: "catalog.item.created.v1", Kind: "inbox", Source: "contract.yaml:11", Subscriber: "billing.CreateInvoice", InboxID: "billing.catalog.item.created.v1", Workers: "enabled", ContractEvidence: "verified", Fields: slices.Clone(fields), Version: "v0.7.0"},
		}}
	}
	check := func(inv EventInventory, policy string, kinds ...string) {
		t.Helper()
		a, err := CheckEventPolicy(inv, []byte(policy), now)
		if err != nil {
			t.Fatal(err)
		}
		b, err := CheckEventPolicy(inv, []byte(policy), now)
		if err != nil || !reflect.DeepEqual(a, b) || len(a) != len(kinds) {
			t.Fatalf("wanted %v, got %#v, %v", kinds, a, err)
		}
		for i, k := range kinds {
			if a[i].Kind != k || a[i].Requirement != 1 || a[i].Topic == "" {
				t.Fatal(k, a)
			}
			if a[i].From == "" || a[i].To == "" || strings.HasPrefix(k, "field_") && a[i].Field == "" {
				t.Fatal(a[i])
			}
		}
	}
	inv := state()
	check(inv, policyLocal)
	inv.Entries = append(inv.Entries, inv.Entries[1])
	check(inv, policyLocal)
	inv.Entries[2].Subscriber = "other.Copy"
	check(inv, policyLocal, "subscriber_conflict")
	inv.Entries[2].InboxID = "other.catalog.item.created.v1"
	inv.Entries[2].Domain = "other"
	check(inv, strings.Replace(policyLocal, "}]", "}, {name: other.Copy, version: v0.7.0}]", 1))
	inv = state()
	inv.Entries[1].Workers = "disabled"
	check(inv, policyLocal, "subscriber_disabled")
	inv.Entries[1].Workers = "unmounted"
	check(inv, policyLocal, "subscriber_disabled")
	inv.Entries[1].Workers = "unknown"
	check(inv, policyLocal, "subscriber_unknown_workers")
	inv.Entries[1].Kind = "dynamic"
	check(inv, policyLocal, "subscriber_unknown")
	inv.Entries[1].Domain = inv.Host
	check(inv, policyLocal, "subscriber_unknown")
	inv.Entries = inv.Entries[:1]
	check(inv, policyLocal, "subscriber_missing")
	inv.Domains = []string{"catalog"}
	check(inv, policyLocal, "subscriber_unknown")
	check(inv, policyHeader+"    noConsumerReason: reviewed export only\n")
	const ext = policyHeader + "    external: [{name: partner, proof: review-17, until: '2026-01-02T00:00:00Z'}]\n"
	check(inv, ext)
	check(inv, strings.Replace(ext, "02T", "01T", 1), "external_expired")
	check(inv, strings.Replace(ext, "}]", ", revoked: true}]", 1), "external_revoked")
	inv = state()
	inv.Entries[0].ContractEvidence = "unverified"
	inv.Entries[1].ContractEvidence = "unverified"
	check(inv, policyLocal, "producer_unknown", "subscriber_unknown")
	inv = state()
	inv.Entries[0].Version = "v0.8.1"
	inv.Entries[1].Version = "v0.7.2"
	check(inv, policyLocal, "producer_version", "subscriber_version")
	if problems, _ := CheckEventPolicy(inv, []byte(policyLocal), now); problems[0].Subscriber != "billing.CreateInvoice" || problems[0].From != "catalog.go:23" || problems[0].To != "contract.yaml:11" {
		t.Fatal(problems)
	}
	inv.Entries[0].Fields = nil
	inv.Entries[1].Version = ""
	check(inv, policyLocal, "producer_unknown", "subscriber_unknown")
	inv = state()
	inv.Entries[0].Workers = "unmounted"
	check(inv, policyLocal, "producer_disabled")
	inv.Entries[0].Kind = "schema"
	check(inv, policyLocal, "producer_missing")
	inv.Targets = nil
	check(inv, policyLocal, "target_missing")
	for _, bad := range []string{policyHeader, policyLocal + "    noConsumerReason: duplicate\n", policyLocal + "    payload: secret\n", strings.Replace(ext, "review-17", "''", 1), strings.Replace(policyLocal, "v0.8.0", "latest", 1)} {
		if _, err := CheckEventPolicy(state(), []byte(bad), now); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
	}
}

func TestEventFieldDirection(t *testing.T) {
	f := gen.EventField{Name: "id", Type: "string", WireType: "string", Required: true}
	future := gen.EventField{Name: "note", Type: "string", WireType: "string", Omit: "empty"}
	old := []gen.EventField{f}
	newer := []gen.EventField{f, future}
	check := func(sent, received []gen.EventField, want ...string) {
		t.Helper()
		var got []string
		compareEventFields(sent, received, func(kind, field string) { got = append(got, kind+"."+field) })
		if !slices.Equal(got, want) {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	check(old, newer)
	check(newer, old, "field_extra.note")
	if _, err := wire.DecodeFields([]byte(`{"id":"a"}`), map[string]wire.Rule{"id": {}, "note": {Optional: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := wire.DecodeFields([]byte(`{"id":"a","note":"b"}`), map[string]wire.Rule{"id": {}}); err == nil {
		t.Fatal("unexpectedly accepted extra field")
	}
	mod := func(f gen.EventField) []gen.EventField { return []gen.EventField{f} }
	x := f
	x.Name = "code"
	check(old, mod(x), "field_missing.code", "field_extra.id")
	x = f
	x.Type, x.WireType = "bool", "bool"
	check(old, mod(x), "field_type.id")
	x = f
	x.Required = false
	check(mod(x), old, "field_optional.id")
	x.Omit = "empty"
	check(old, mod(x))
	x = f
	x.Constraints = true
	check(old, mod(x), "field_unknown.id")
	x = f
	x.Enum = []string{"a", "b"}
	check(old, mod(x), "field_unknown.id")
	y := f
	y.Enum = []string{"a"}
	check(mod(y), mod(x))
	check(mod(x), mod(y), "field_enum.id")
	x = gen.EventField{Name: "id", Type: "*timestamp", WireType: "string", Omit: "empty"}
	check(mod(x), old, "field_optional.id")
	x = gen.EventField{Name: "id", Type: "timestamp", WireType: "string"}
	check(mod(x), old)
	x.WireType = "unknown"
	check(mod(x), old, "field_unknown.id")
}
