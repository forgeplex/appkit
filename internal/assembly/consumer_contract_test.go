package assembly

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/contracttest"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

func TestResolvePinnedConsumer(t *testing.T) {
	const module = "example.org/sample-contracts"
	const config = `version: 2
kind: domain
domain: catalog
module: example.org/catalog
contracts: example.org/sample-contracts
packages:
- path: example.org/sample-contracts/stock
  consumes:
  - {type: Service, field: Stock, methods: [Lookup, Fetch]}
  - {type: Service, field: Replica, name: west, optional: true, methods: [Fetch]}
`
	const gomod = "module example.org/catalog\n\ngo 1.27.4\nrequire example.org/sample-contracts v1.0.0\n"
	dir := t.TempDir()
	write(t, dir, declaration, []byte(config))
	write(t, dir, APIFile, []byte(empty))
	write(t, dir, "go.mod", []byte(gomod))
	p, err := manifest.ParseV2([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	if files, err := Render(p, []byte(empty)); err == nil || files != nil {
		t.Fatal("pure render silently widened missing contract")
	}
	if err := Generate(t.Context(), dir, false); err == nil || !strings.Contains(err.Error(), "未核验") {
		t.Fatal(err)
	}
	contracttest.Pin(t, dir, module, "v1.0.0", map[string]string{"stock/service.go": `package stock
import "context"
type Request struct{}
type Reply struct{}
type Service interface {
 Fetch(context.Context, Request)(Reply,error)
 Lookup(context.Context) error
 Unselected(context.Context) error
}
`})
	m, _, err := readSources(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []gen.ConsumerMethod{{Name: "Fetch", Request: "Request", Response: "Reply"}, {Name: "Lookup"}}
	if !slices.Equal(m.ConsumerMethods["Stock"], want) || !slices.Equal(m.ConsumerMethods["Replica"], want[:1]) {
		t.Fatal(m.ConsumerMethods)
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		plan, err := Plan(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		write(t, dir, name, append(before, '\n'))
		if _, err = workspace.Apply(t.Context(), dir, plan); err == nil {
			t.Fatalf("stale %s accepted", name)
		}
		write(t, dir, name, before)
	}
	if err = Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err = Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	write(t, dir, declaration, []byte(strings.Replace(config, "Lookup", "Removed", 1)))
	if err = Generate(t.Context(), dir, false); err == nil || !strings.Contains(err.Error(), ".appkit.yml:9") || !strings.Contains(err.Error(), "Removed") {
		t.Fatal(err)
	}
}
