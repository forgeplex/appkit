package wire

import (
	"testing"
)

func FuzzDecodeFields(f *testing.F) {
	seeds := []string{
		`{"name":"alice"}`,
		`{"name":"alice","note":null}`,
		`{"name":"alice","note":"null"}`,
		`{"name":"alice","name":"bob"}`,
		`{"\u006eame":"alice","name":"bob"}`,
		`{"name":"\uD800"}`,
		`{"name":"ok\u0000bad"}`,
		`{"name":"alice","count":42,"tags":["a","b"]}`,
		`{"name":"alice","extra":1}`,
		`{}`,
		`{"name":"alice"} trailing`,
		`[]`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	rules := map[string]Rule{
		"name":  {},
		"note":  {Optional: true, Nullable: true},
		"count": {Optional: true, Type: "int64", Min: "0", Max: "1000"},
		"tags":  {Optional: true, Nullable: true, MaxItems: 5, Items: &Rule{MaxLength: 16}},
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		out, err := DecodeFields(data, rules)
		if err != nil {
			return
		}
		// Invariant 1: required field "name" must always be present and valid text.
		name, ok := out["name"]
		if !ok || !ValidText(name) {
			t.Fatalf("accepted invalid required field name=%q ok=%v for %q", name, ok, data)
		}
		// Invariant 2: for nullable plain string "note", value is either NullValue or ValidText (never NUL-containing non-sentinel).
		if note, exists := out["note"]; exists && note != NullValue {
			if !ValidText(note) {
				t.Fatalf("accepted invalid note=%q for %q", note, data)
			}
		}
		// Invariant 3: no unknown keys.
		for k := range out {
			if _, known := rules[k]; !known {
				t.Fatalf("unknown key %q returned for %q", k, data)
			}
		}
	})
}
