package gen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const publishedEvents = `version: 1
package: fixture
system: fixture
types:
  - name: Entry
    fields: [{name: id, type: string}, {name: label, type: string, omit: empty}]
events:
  - name: Sent
    topic: fixture.sent.v1
    fields: &outcome
      - {name: id, type: string, required: true}
      - {name: entries, type: "[]Entry"}
      - {name: values, type: "map[string]string", omit: empty}
      - {name: labels, type: "[]string"}
      - {name: count, type: int}
      - {name: at, type: "*timestamp", omit: empty}
  - name: Failed
    topic: fixture.failed.v1
    fields: *outcome
`

func TestPublishedEventFields(t *testing.T) {
	for _, pair := range [][2]string{
		{"[]Entry", "[]Missing"}, {"[]Entry", "[][]Entry"}, {"[]Entry", "[]any"},
		{"map[string]string", "map[string]any"}, {"type: int", "type: float64"},
		{"required: true", "required: true, omit: empty"}, {"omit: empty", "omit: other"},
		{"\"*timestamp\", omit: empty", "\"*timestamp\""},
	} {
		if _, err := RenderPublishedPackage("contract.yaml", []byte(strings.Replace(publishedEvents, pair[0], pair[1], 1)), "fixture"); err == nil {
			t.Errorf("accepted %q", pair)
		}
	}
	const rpc = `
methods:
  - name: Lookup
    doc: Look up an entry
    path: /lookup
    request: [{name: entry, type: Entry}]
`
	if _, err := RenderPublishedPackage("contract.yaml", []byte(publishedEvents+rpc), "fixture"); err == nil || !strings.Contains(err.Error(), "omit") {
		t.Fatalf("shared RPC value: %v", err)
	}
	const encoded = `  - name: Summary
    topic: fixture.summary.v1
    fields:
      - {name: at, type: timestamp}
      - {name: amount, type: decimal}
      - {name: entries, type: "[]Entry", omit: empty}
      - {name: number, type: int64, omit: empty}
      - {name: active, type: bool, omit: empty}
`
	p, err := RenderPublishedPackage("contract.yaml", []byte(publishedEvents+encoded), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Internal) != 0 || len(p.Files) != 2 {
		t.Fatal("unexpected service artifacts")
	}
	dir := newTransportFixture(t)
	p.Files["events_test.go"] = []byte(`package fixture
import("testing";"time";"strings";"github.com/forgeplex/appkit/contract/wire")
func TestInbox(t *testing.T) {
 rules:=map[string]wire.Rule{
    "amount":{}, "at":{}, "number":{Optional:true}, "active":{Optional:true},
    "entries":{Optional:true,MaxItems:2,Items:&wire.Rule{Fields:map[string]wire.Rule{"id":{},"label":{Optional:true}}}},
 }
 s:=Summary{At:time.Unix(1,0).UTC(),Amount:"10.00",Entries:[]Entry{{ID:"first"}}}
 read:=func(ok bool){
    t.Helper()
    e,err:=s.Event()
    if err!=nil{t.Fatal(err)}
    fields,err:=wire.DecodeFields(e.Payload,rules)
    if (err==nil)!=ok{t.Fatalf("payload=%s err=%v",e.Payload,err)}
    if ok && (fields["amount"]!="10.00" || fields["at"]!="1970-01-01T00:00:01Z"){t.Fatal(fields)}
 }
 read(true)
 s.Number=1
 read(false)
 s.Number=0
 s.Active=true
 read(false)
}
func TestRoundTrip(t *testing.T){
 sent:=Sent{ID:"a", Entries:[]Entry{{ID:"b"}},Count:1,Labels:[]string{"one"}}
 event,err:=sent.Event()
 if err!=nil||event.Topic!=TopicSent||strings.Contains(string(event.Payload),"\"label\"")||strings.Contains(string(event.Payload),"at")||strings.Contains(string(event.Payload),"values"){t.Fatal(event,err)}
 decoded,err:=ParseSent(event)
 if err!=nil||len(decoded.Entries)!=1||decoded.Entries[0].ID!="b"||decoded.Count!=1||decoded.Labels[0]!="one"{t.Fatal(decoded,err)}
 if _,err:=ParseFailed(event);err==nil{t.Fatal("accepted wrong topic")}
 at:=time.Unix(10,0).UTC()
 failed:=Failed(sent)
 failed.At=&at
 failed.Values=map[string]string{"detail":"sample"}
 event,err=failed.Event()
 if err!=nil||event.Topic!=TopicFailed{t.Fatal(event,err)}
 got,err:=ParseFailed(event)
 if err!=nil||got.At==nil||!got.At.Equal(at)||got.Values["detail"]!="sample"{t.Fatal(got,err)}
 event.Payload=[]byte("{}")
 if _,err:=ParseFailed(event);err==nil{t.Fatal("missing required field")}
}
`)
	for name, body := range p.Files {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	runTransportFixture(t, dir)
}

func TestServiceEventsV2(t *testing.T) {
	const service = `version: 2
package: fixture
system: fixture
types:
  - name: Item
    fields: [{name: id, type: string}]
methods:
  - name: Lookup
    kind: unary
    doc: Look up an item
    path: /v2/lookup
    response: [{name: item, type: Item}]
`
	const events = `events:
  - name: Updated
    topic: item.updated
    fields: &payload
      - {name: items, type: "[]Item"}
  - name: Replaced
    topic: item.replaced
    fields: *payload
`
	for _, pair := range [][2]string{
		{"[]Item", "[]ItemV2"}, {"[]Item", "[]Missing"}, {"Updated", "Item"}, {"Updated", "LookupResponse"}, {"Updated", "Service"},
		{"name: Updated", "name: Updated, typo: true"}, {"name: items", "name: items, typo: true"},
		{"item.replaced", "item.updated"}, {"name: Replaced", "name: Updated"},
	} {
		if _, err := RenderPublishedPackage("contract.yaml", []byte(service+strings.Replace(events, pair[0], pair[1], 1)), "fixture"); err == nil {
			t.Errorf("accepted %q", pair)
		}
	}
	dir := newTransportFixture(t)
	source := filepath.Join(t.TempDir(), "contract.yaml")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(source, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(service + events)
	if err := Contract(source, dir); err != nil {
		t.Fatal(err)
	}
	if err := CheckContract(source, dir); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(dir, "event_test.go")
	if err := os.WriteFile(test, []byte(`package fixture
import "testing"
func TestEvent(t *testing.T){
 event,err:=(UpdatedV2{Items:[]ItemV2{{ID:"a"}}}).Event()
 if err!=nil||event.Topic!="item.updated"{t.Fatal(event,err)}
 if _,err:=ParseReplacedV2(event);err==nil{t.Fatal("wrong topic")}
 got,err:=ParseUpdatedV2(event)
 if err!=nil||len(got.Items)!=1||got.Items[0].ID!="a"{t.Fatal(got,err)}
}
`), 0600); err != nil {
		t.Fatal(err)
	}
	runTransportFixture(t, dir)
	if err := os.Remove(test); err != nil {
		t.Fatal(err)
	}
	write(service)
	if err := CheckContract(source, dir); err == nil {
		t.Fatal("undetected obsolete events")
	}
	if err := Contract(source, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, v2EventsFile)); !os.IsNotExist(err) {
		t.Fatal("stale V2 events", err)
	}
	if err := CheckContract(source, dir); err != nil {
		t.Fatal(err)
	}
}
