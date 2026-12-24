package wire

import (
	"encoding/json"
	"math"
	"testing"
)

func TestTypedScalarsAndRaw(t *testing.T) {
	rules := map[string]Rule{
		"count":    {Type: "int", Min: "0", Max: "100"},
		"total":    {Type: "int64", Min: "-10"},
		"ratio":    {Type: "float64", Min: "0", Max: "1"},
		"active":   {Type: "bool"},
		"note":     {AllowEmpty: true},
		"approval": {Optional: true, Nullable: true, Fields: map[string]Rule{"approver": {}}},
		"meta":     {Type: "raw", Optional: true, Nullable: true, RawBytes: 128},
	}
	for k, r := range rules {
		if err := r.Check(); err != nil {
			t.Fatalf("rule %s invalid: %v", k, err)
		}
	}

	valid := `{"count":0,"total":-5,"ratio":0.25,"active":false,"note":"","approval":null,"meta":{"nested":[1,true,"x"]}}`
	out, err := DecodeFields([]byte(valid), rules)
	if err != nil {
		t.Fatalf("expected valid payload: %v", err)
	}
	if out["count"] != "0" || out["active"] != "false" || out["note"] != "" || out["approval"] != "null" {
		t.Fatalf("unexpected decoded map: %#v", out)
	}

	var count int
	if err := Bind(out["count"], &count); err != nil || count != 0 {
		t.Fatalf("bind count: %v %d", err, count)
	}
	var active bool
	if err := Bind(out["active"], &active); err != nil || active {
		t.Fatalf("bind active: %v %v", err, active)
	}
	var meta json.RawMessage
	if err := Bind(out["meta"], &meta); err != nil || string(meta) != `{"nested":[1,true,"x"]}` {
		t.Fatalf("bind meta: %v %s", err, meta)
	}

	// Reject wrong wire types, out-of-bounds, quoted numbers/bools, oversized raw
	for _, bad := range []string{
		`{"count":"0","total":1,"ratio":0.5,"active":true,"note":""}`,
		`{"count":1.5,"total":1,"ratio":0.5,"active":true,"note":""}`,
		`{"count":101,"total":1,"ratio":0.5,"active":true,"note":""}`,
		`{"count":-0,"total":1,"ratio":0.5,"active":true,"note":""}`,
		`{"count":1,"total":1,"ratio":1.5,"active":true,"note":""}`,
		`{"count":1,"total":1,"ratio":0.5,"active":"true","note":""}`,
		`{"count":1,"total":1,"ratio":0.5,"active":1,"note":""}`,
		`{"count":1,"total":1,"ratio":0.5,"active":true,"note":null}`,
		`{"count":1,"total":1,"ratio":0.5,"active":true,"note":"","meta":"` + string(make([]byte, 140)) + `"}`,
	} {
		if _, err := DecodeFields([]byte(bad), rules); err == nil {
			t.Fatalf("expected error for %s", bad)
		}
	}

	// Local Go Validate checks
	if err := rules["count"].Validate("count", 0); err != nil {
		t.Fatalf("validate int 0: %v", err)
	}
	if err := rules["count"].Validate("count", 101); err == nil {
		t.Fatal("expected out of range int error")
	}
	if err := rules["ratio"].Validate("ratio", math.NaN()); err == nil {
		t.Fatal("expected NaN error")
	}
	if err := rules["active"].Validate("active", false); err != nil {
		t.Fatalf("validate bool false: %v", err)
	}
	if err := rules["note"].Validate("note", ""); err != nil {
		t.Fatalf("validate allow_empty: %v", err)
	}
	if err := rules["meta"].Validate("meta", json.RawMessage(`{"k":1}`)); err != nil {
		t.Fatalf("validate raw: %v", err)
	}
	if err := rules["meta"].Validate("meta", json.RawMessage(`not-json`)); err == nil {
		t.Fatal("expected invalid raw JSON error")
	}
}
