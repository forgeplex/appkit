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
	p, err := RenderPublishedPackage("contract.yaml", []byte(publishedEvents), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Internal) != 0 || len(p.Files) != 2 {
		t.Fatal("unexpected service artifacts")
	}
	dir := newTransportFixture(t)
	p.Files["events_test.go"] = []byte(`package fixture
import("testing";"time";"strings")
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
