package wire

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
)

func TestRequiredFields(t *testing.T) {
	for _, raw := range []string{`{}`, `null`, `{"id":null}`, `{"ID":"x"}`, `{"id":1}`, `{"id":"x","extra":"y"}`, `{"id":"x","\u0069d":"y"}`, `{"id":"x"}{}`, `{"id":" "}`, `{"id":"\u0000"}`, `{"id":"` + strings.Repeat("x", FieldLimit) + `"}`} {
		if _, err := ReadFields(strings.NewReader(raw), map[string]Rule{"id": {}}); !apperr.Is(err, apperr.CodeInvalidArgument) {
			t.Fatalf("unexpected %v for %d bytes", err, len(raw))
		}
	}
	if v, err := ReadFields(strings.NewReader(`{"id":"0"}`), map[string]Rule{"id": {}}); err != nil || v["id"] != "0" {
		t.Fatal(v, err)
	}
	if _, err := ReadFields(nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFields(strings.NewReader("{}"), nil); err == nil {
		t.Fatal("unexpected payload")
	}
	if err := (Rule{}).Validate("id", "sensitive\x00"); err == nil || strings.Contains(err.Error(), "sensitive") || apperr.From(err).Details()["field"] != "id" {
		t.Fatal(err)
	}
}

func TestUnicodeEscapes(t *testing.T) {
	for _, v := range []string{`\uD800`, `\uDC00`, `\ud800\u0061`, `\ud800\\udc00`} {
		if _, err := DecodeFields([]byte(`{"id":"`+v+`"}`), map[string]Rule{"id": {}}); err == nil {
			t.Fatal(v)
		}
	}
	for raw, want := range map[string]string{`\ud83d\ude80`: "🚀", `\\ud800`: `\ud800`, `\ufffd`: "�"} {
		fields, err := DecodeFields([]byte(`{"id":"`+raw+`"}`), map[string]Rule{"id": {}})
		if err != nil || fields["id"] != want {
			t.Fatal(raw, fields, err)
		}
	}
}

func TestOmitOnlyDeclaredOptionalScalar(t *testing.T) {
	rules := map[string]Rule{"filter": {Optional: true}, "limit": {}}
	raw := `{"limit":"1"}`
	fields, err := ReadFields(strings.NewReader(raw), rules)
	if _, ok := fields["filter"]; err != nil || ok || fields["limit"] != "1" {
		t.Fatal(fields, err)
	}
	if body, err := DecodeFields([]byte(raw), rules); err != nil || len(body) != 1 || body["limit"] != "1" {
		t.Fatal(body, err)
	}
	for _, input := range []string{`{}`, `{"limit":"1","filter":null}`, `{"limit":"1","filter":""}`, `{"limit":"1","filter":"a","filter":"b"}`} {
		if _, err := DecodeFields([]byte(input), rules); err == nil {
			t.Fatal(input)
		}
		if _, err := ReadFields(strings.NewReader(input), rules); err == nil {
			t.Fatal(input)
		}
	}
}
