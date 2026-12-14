package wire

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestDynamicDocument(t *testing.T) {
	var doc struct{ Values []any }
	if err := DecodeDocument(strings.NewReader("{\"Values\":[123456789012345678901,1.20e-3]}\n"), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Values) != 2 || doc.Values[0] != json.Number("123456789012345678901") || doc.Values[1] != json.Number("1.20e-3") {
		t.Fatal(doc.Values)
	}
	for _, input := range []string{"", "{", "1 2", "[]junk", "true {}", "0\u00a0"} {
		var v any = "before"
		if err := UnmarshalDocument([]byte(input), &v); err == nil || v != "before" {
			t.Fatalf("%q changed value or accepted: %v", input, err)
		}
	}
	var n int
	if UnmarshalDocument([]byte("1.5"), &n) == nil {
		t.Fatal("fractional integer")
	}
	failure := errors.New("lost tail")
	if err := DecodeDocument(io.MultiReader(strings.NewReader("1"), iotest.ErrReader(failure)), &n); !errors.Is(err, failure) {
		t.Fatal(n, err)
	}
}
