package wire

import (
	"github.com/forgeplex/appkit/apperr"
	"testing"
)

func TestComposite(t *testing.T) {
	r := Rule{Items: &Rule{Fields: map[string]Rule{"id": {}, "title": {}}}, MinItems: 1, MaxItems: 2}
	fields := map[string]Rule{"lines": r}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ raw, path string }{
		{`null`, "lines"}, {`[]`, "lines"}, {`[null]`, "lines[0]"},
		{`[{"id":"x"}]`, "lines[0].title"},
		{`[{"id":"x","title":"y","extra":"z"}]`, "lines[0]"},
		{`[{"id":"x","title":null}]`, "lines[0].title"},
		{`[{"id":"x","title":"y","\u0069d":"x"}]`, "lines[0].id"},
		{`[{"id":"a","title":"a"},{"id":"b","title":"b"},{"id":"c","title":"c"}]`, "lines"},
	} {
		_, err := DecodeFields([]byte(`{"lines":`+tc.raw+`}`), fields)
		if err == nil || apperr.From(err).Details()["field"] != tc.path {
			t.Fatalf("%s: %v", tc.raw, err)
		}
	}
	for _, raw := range []string{`{"lines":[{"id":"x","title":"y"}]}`, `{"lines":[{ "title":"y", "id":"x"}]}`} {
		got, err := DecodeFields([]byte(raw), fields)
		if err != nil || got["lines"] != `[{"id":"x","title":"y"}]` {
			t.Fatal(got, err)
		}
	}
	for _, rule := range []Rule{{Items: &Rule{}}, {Fields: map[string]Rule{}}, {MaxItems: 1}, {Items: &Rule{}, MaxItems: 1001}, {Items: &Rule{}, MaxItems: 1, Fields: map[string]Rule{"a": {}}}} {
		if rule.Check() == nil {
			t.Fatal(rule)
		}
	}
}
