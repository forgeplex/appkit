package gen_test

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/gen"
)

func TestV1InternalUnaryRequestOmitEmptyString(t *testing.T) {
	const spec = `version: 1
package: fixture
system: sample
methods:
  - name: Echo
    internalRPC: service
    path: /echo
    doc: Exchange a value.
    request:
      - {name: snapshot, type: string, omit: empty}
      - {name: label, type: string, required: true}
      - {name: count, type: int64}
      - {name: active, type: bool}
    response:
      - {name: snapshot, type: string}
`
	files, err := gen.RenderContractSource("contract.yaml", []byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	service := string(files["service.gen.go"])
	if strings.Count(service, `json:"snapshot,omitempty"`) != 1 {
		t.Fatalf("expected only the request snapshot tag to change:\n%s", service)
	}
	for _, tag := range []string{`json:"snapshot"`, `json:"label"`, `json:"count"`, `json:"active"`} {
		if !strings.Contains(service, tag) {
			t.Errorf("missing unchanged tag %s", tag)
		}
	}
	for _, c := range []struct{ name, old, new string }{
		{"required", "snapshot, type: string, omit: empty", "snapshot, type: string, required: true, omit: empty"},
		{"numeric", "snapshot, type: string, omit: empty", "snapshot, type: int64, omit: empty"},
		{"boolean", "snapshot, type: string, omit: empty", "snapshot, type: bool, omit: empty"},
		{"unknown", "omit: empty", "omit: zero"},
		{"response", "response:\n      - {name: snapshot, type: string}", "response:\n      - {name: snapshot, type: string, omit: empty}"},
		{"non-internal", "    internalRPC: service\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := gen.RenderContractSource("contract.yaml", []byte(strings.Replace(spec, c.old, c.new, 1)))
			if err == nil || !strings.Contains(err.Error(), "invalid omit") {
				t.Fatalf("want invalid omit, got %v", err)
			}
		})
	}
}
