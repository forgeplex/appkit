package gen

import (
	"bytes"
	"strings"
	"testing"
)

func TestContractFacts(t *testing.T) {
	section := func(name, field string) string {
		t.Helper()
		_, tail, ok := strings.Cut(string(mustRead(t, "testdata/"+name+".yaml")), "\n"+field+":")
		if !ok {
			t.Fatal(field)
		}
		return tail
	}
	facts := "\nerrors:" + section("codes", "codes") + "\nevents:" + section("events", "events")
	for _, input := range []string{"version: 1\npackage: genfixture\n", string(mustRead(t, "testdata/contract.yaml"))} {
		files, err := RenderContractSource("contract.yaml", []byte(input+facts))
		if err != nil {
			t.Fatal(err)
		}
		for name, fixture := range map[string]string{"contract_events.gen.go": "events.gen.go", "contract_errors.gen.go": "codes.gen.go"} {
			if !bytes.Equal(files[name], mustRead(t, "genfixture/"+fixture)) {
				t.Fatalf("%s differs from compiled fixture", name)
			}
		}
		if !strings.Contains(input, "methods:") && len(files) != 2 {
			t.Fatalf("unexpected bindings: %v", contractOutputFilenames(files))
		}
	}
	for _, bad := range []string{
		strings.Replace(facts, "EntryPosted", "Entry", 1),
		strings.Replace(facts, "status: 422", "status: 200", 1),
		strings.Replace(facts, "ledger.entry.posted", "bad topic", 1),
	} {
		if _, err := RenderContractSource("contract.yaml", append(mustRead(t, "testdata/contract.yaml"), bad...)); err == nil {
			t.Fatalf("invalid facts accepted: %s", bad)
		}
	}
}
