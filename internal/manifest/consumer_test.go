package manifest

import (
	"slices"
	"strings"
	"testing"
)

const methodManifest = `version: 2
kind: domain
domain: order
module: github.com/forgeplex/domain-order
packages:
- path: github.com/forgeplex/domain-stock/contract/stockv1
  consumes:
  - type: Service
    field: Stock
`

func TestConsumerMethods(t *testing.T) {
	for _, s := range []string{"[]", "null", "~", "", "[null]", "[A, A]", "[Fetch, 10]", "[private]", "[A.B]", "[Get, null]", "[Get, true]", "[A\n, A]"} {
		if _, err := ParseV2([]byte(methodManifest + "    methods: " + s + "\n")); err == nil || !strings.Contains(err.Error(), ".appkit.yml:1") {
			t.Errorf("accepted or missing location %q: %v", s, err)
		}
	}
	for _, s := range []string{"", "    name: west\n", "    nameFrom: Region\n", "    optional: true\n"} {
		source := methodManifest + "    methods: [List, Fetch]\n" + s
		p, err := ParseV2([]byte(source))
		if err != nil {
			t.Fatal(source, err)
		}
		if got := p.Packages[0].Consumes[0]; !slices.Equal(got.Methods, []string{"Fetch", "List"}) || got.MethodsLine != 10 {
			t.Fatal(got)
		}
	}
	for _, suffix := range []string{
		"  - {type: Service, field: Same, methods: [Lookup]}",
		"  - {type: Service, field: Stock, name: west, methods: [Lookup]}",
		"  - {type: Service, field: Other, name: west, nameFrom: Region, methods: [Lookup]}",
		"  - {type: ServiceV3, field: Another, methods: [Lookup]}",
	} {
		if _, err := ParseV2([]byte(methodManifest + suffix)); err == nil || !strings.Contains(err.Error(), ".appkit.yml:10") {
			t.Errorf("expected location for %q: %v", suffix, err)
		}
	}
	p, err := ParseV2([]byte(methodManifest))
	if err != nil || p.Packages[0].Consumes[0].Methods != nil {
		t.Fatal(p, err)
	}
	_, err = ParseV2([]byte(strings.Replace(methodManifest, "Service", "StreamingServiceV2", 1) + "    methods: [Watch]\n"))
	if err == nil || !strings.Contains(err.Error(), ".appkit.yml:10") {
		t.Fatal(err)
	}
}
