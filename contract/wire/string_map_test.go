package wire

import (
	"strings"
	"testing"
)

func TestStringMap(t *testing.T) {
	r := Rule{StringMapBytes: 4}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	fields := map[string]Rule{"labels": r}
	for _, raw := range []string{`{}`, `{"labels":null}`, `{"labels":[]}`, `{"labels":{"a":"" ,"\u0061":""}}`, `{"labels":{"a":null}}`, `{"labels":{"a":[]}}`, `{"labels":{"a":3}}`, `{"labels":{"":"\u0000"}}`, `{"labels":{"\u0000":""}}`, `{"labels":{"你":"好"}}`, `{"labels":{"a":"1","b":"22"}}`} {
		if _, err := ReadFields(strings.NewReader(raw), fields); err == nil {
			t.Error("request", raw)
		}
		if _, err := DecodeReply([]byte(raw), fields); err == nil {
			t.Error("reply", raw)
		}
	}
	for _, raw := range []string{`{"labels":{"你":" ","":""}}`, `{"labels":{"":"","你":" "}}`} {
		m, err := ReadFields(strings.NewReader(raw), fields)
		if err != nil || m["labels"] != `{"":"","你":" "}` {
			t.Fatal(m, err)
		}
		var labels map[string]string
		if Bind(m["labels"], &labels) != nil || r.Validate("labels", labels) != nil {
			t.Fatal(labels)
		}
	}
	for _, v := range []any{map[string]string(nil), map[string]string{"a": "1234"}, map[string]string{"a": "\x00"}, map[string]string{"\xff": ""}, map[string]any{"a": "b"}, nil} {
		if r.Validate("labels", v) == nil {
			t.Errorf("accepted %#v", v)
		}
	}
	for _, bad := range []Rule{{StringMapBytes: -1}, {StringMapBytes: 65537}, {StringMapBytes: 4, Format: "uuid"}, {StringMapBytes: 4, Fields: map[string]Rule{"key": {}}}, {StringMapBytes: 4, Items: &Rule{}, MaxItems: 3}, {StringMapBytes: 4, MinItems: 1}} {
		if bad.Check() == nil {
			t.Error(bad)
		}
	}
	r.Optional = true
	if r.Check() != nil || r.Validate("labels", map[string]string(nil)) != nil || r.Validate("labels", map[string]string{}) != nil {
		t.Fatal("optional labels")
	}
}
