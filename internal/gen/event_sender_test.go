package gen

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEventPayloadShape(t *testing.T) {
	// The event and DTO keep their original declaration spelling in the
	// inventory. Only the generated V2 Go identifiers gain a suffix.
	const schema = `version: 1
package: fixture
system: fixture
types:
  - name: Entry
    fields:
      - {name: price, type: decimal}
      - {name: codes, type: "[]string"}
      - {name: count, type: int64}
events:
  - name: Shipped
    topic: item.shipped
    fields:
      - {name: id, type: string, required: true}
      - {name: total, type: decimal}
      - {name: created, type: timestamp}
      - {name: updated, type: "*timestamp", omit: empty}
      - {name: ready, type: bool}
      - {name: copies, type: int}
      - {name: entries, type: "[]Entry"}
      - {name: labels, type: "[]string"}
      - {name: values, type: "map[string]string", omit: empty}
`
	const rpc = `methods:
  - name: Lookup
    kind: unary
    doc: Look up an item
    path: /v2/lookup
    response: [{name: item, type: Entry}]
`
	item := &EventField{Type: "string", WireType: "string", Required: true}
	want := []EventField{
		{Name: "id", Type: "string", WireType: "string", Required: true},
		{Name: "total", Type: "decimal", WireType: "string"},
		{Name: "created", Type: "timestamp", WireType: "string"},
		{Name: "updated", Type: "*timestamp", WireType: "string", Omit: "empty"},
		{Name: "ready", Type: "bool", WireType: "bool"},
		{Name: "copies", Type: "int", WireType: "number"},
		{Name: "entries", Type: "[]Entry", WireType: "array", Items: &EventField{Type: "Entry", WireType: "object", Required: true, Fields: []EventField{
			{Name: "price", Type: "decimal", WireType: "string", Required: true},
			{Name: "codes", Type: "[]string", WireType: "array", Required: true, Items: item},
			{Name: "count", Type: "int64", WireType: "number", Required: true},
		}}},
		{Name: "labels", Type: "[]string", WireType: "array", Items: item},
		{Name: "values", Type: "map[string]string", WireType: "map[string]string", Omit: "empty"},
	}
	const test = `package fixture
import("testing";"time";"encoding/json")
func TestPayload(t *testing.T) {
 now:=time.Unix(1,0).UTC()
 msg:=ShippedSUFFIX{ID:"i",Total:"1.20",Created:now,Ready:true,Copies:3,Entries:[]EntrySUFFIX{{Price:"1.20",Codes:[]string{"ok"},Count:2}},Labels:[]string{"blue"}}
 evt,err:=msg.Event()
 if err!=nil{t.Fatal(err)}
 var got map[string]any
 if err=json.Unmarshal(evt.Payload,&got);err!=nil{t.Fatal(err)}
 entry:=got["entries"].([]any)[0].(map[string]any)
 if len(got)!=7||got["id"]!="i"||got["total"]!="1.20"||got["created"]!="1970-01-01T00:00:01Z"||got["ready"]!=true||got["copies"]!=float64(3)||got["labels"].([]any)[0]!="blue"||entry["count"]!=float64(2)||entry["price"]!="1.20"||entry["codes"].([]any)[0]!="ok"{t.Fatal(got)}
 msg.Updated=&now
 msg.Values=map[string]string{"key":"sample"}
 evt,err=msg.Event()
 if err!=nil{t.Fatal(err)}
 if err=json.Unmarshal(evt.Payload,&got);err!=nil||len(got)!=9||got["updated"]!=got["created"]||got["values"].(map[string]any)["key"]!="sample"{t.Fatal(got,err)}
}
`
	for _, tc := range []struct{ name, suffix, source string }{
		{"V1", "", schema},
		{"V2", "V2", strings.Replace(schema, "version: 1", "version: 2", 1) + rpc},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := RenderPublishedPackage("contract.yaml", []byte(tc.source), "fixture")
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Events) != 1 || !reflect.DeepEqual(p.Events[0].Fields, want) {
				t.Fatalf("unexpected event evidence %+v", p.Events)
			}
			dir := newTransportFixture(t)
			p.Files["wire_test.go"] = []byte(strings.ReplaceAll(test, "SUFFIX", tc.suffix))
			for name, body := range p.Files {
				if err := os.WriteFile(filepath.Join(dir, name), body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			runTransportFixture(t, dir)
		})
	}
}

func TestEventItemOptionalityAndUnknown(t *testing.T) {
	schema := strings.Replace(publishedEvents, "{name: label, type: string, omit: empty}", "{name: label, type: string, omit: empty}, {name: at, type: timestamp, omit: empty}, {name: links, type: refs, omit: empty}", 1)
	p, err := RenderPublishedPackage("contract.yaml", []byte(schema), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	got := p.Events[0].Fields[1].Items.Fields
	want := []EventField{
		{Name: "id", Type: "string", WireType: "string", Required: true},
		{Name: "label", Type: "string", WireType: "string", Omit: "empty"},
		{Name: "at", Type: "timestamp", WireType: "string", Required: true},
		{Name: "links", Type: "refs", WireType: "map[string]string", Required: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	for _, typ := range []string{"unrecognized", "[]Missing", strings.Repeat("[]", 1000) + "string"} {
		field := eventWireField(fieldDef{Type: typ}, nil, 0)
		for field.Items != nil {
			field = *field.Items
		}
		if field.WireType != "unknown" {
			t.Fatalf("unsupported type inferred as %v", field)
		}
	}
}
