package assembly

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/workspace"
)

const published = `version: 1
package: fixturev2
system: greet
methods:
  - {name: Ping, path: /ping, doc: Ping}
errors:
  - {code: GREET_NOT_FOUND, status: 404, message: not found}
events:
  - {name: Pinged, topic: greet.pinged, fields: [{name: id, type: string}]}
`

func packageProject(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	write(t, d, declaration, []byte(project))
	write(t, d, APIFile, []byte(empty))
	return d
}

func TestPublishedPackages(t *testing.T) {
	const base = "contract/fixturev2/"
	d := packageProject(t)
	write(t, d, base+"helper.go", []byte("package fixturev2\n"))
	input := base + "contract.yaml"
	write(t, d, input, []byte(published))
	run := func(check, pass bool) {
		t.Helper()
		if err := Generate(t.Context(), d, check); (err == nil) != pass {
			t.Fatalf("check=%v pass=%v: %v", check, pass, err)
		}
	}
	run(true, false)
	run(false, true)
	run(true, true)
	for _, name := range []string{"service.gen.go", "wrap.gen.go", "openapi.yaml", "client.gen.go", "server.gen.go", "contract_errors.gen.go", "contract_events.gen.go"} {
		data, err := os.ReadFile(filepath.Join(d, base, name))
		if err != nil || !intact(base+name, data) {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.HasSuffix(name, ".yaml") && !bytes.HasPrefix(data, []byte("# ")) {
			t.Fatal("invalid YAML header")
		}
	}
	plan, err := Plan(t.Context(), d)
	if err != nil || plan.SnapshotDigest() != plan.FinalDigest() {
		t.Fatal("non-idempotent render", err)
	}
	openapi := filepath.Join(d, base, "openapi.yaml")
	original, err := os.ReadFile(openapi)
	if err != nil {
		t.Fatal(err)
	}
	edit := append(bytes.Clone(original), []byte("# edit\n")...)
	write(t, d, base+"openapi.yaml", edit)
	run(true, false)
	run(false, false)
	stream, err := os.ReadFile("../gen/testdata/contract_v2.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write(t, d, input, stream)
	run(false, false)
	if b, err := os.ReadFile(openapi); err != nil || !bytes.Equal(b, edit) {
		t.Fatal("lost edit")
	}
	write(t, d, base+"openapi.yaml", original)
	run(false, true)
	run(true, true)
	if _, err := os.Stat(openapi); !os.IsNotExist(err) {
		t.Fatal("stale unary schema")
	}
	if _, err := os.Stat(filepath.Join(d, base, "service_v2.gen.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(d, input)); err != nil {
		t.Fatal(err)
	}
	run(true, false)
	run(false, true)
	run(true, true)
	entries, err := os.ReadDir(filepath.Join(d, base))
	if err != nil || len(entries) != 1 || entries[0].Name() != "helper.go" {
		t.Fatal(entries, err)
	}
}

func TestPublishedPackageInputs(t *testing.T) {
	const source = "contract/fixturev2/contract.yaml"
	for _, tc := range []struct{ file, data string }{
		{source, strings.Replace(published, "Ping", "Pong", 1)},
		{"contract/other/contract.yaml", strings.Replace(published, "fixturev2", "other", 1)},
		{"contract/fixturev2/events.yaml", "events: []"},
	} {
		d := packageProject(t)
		write(t, d, source, []byte(published))
		plan, err := Plan(t.Context(), d)
		if err != nil {
			t.Fatal(err)
		}
		write(t, d, tc.file, []byte(tc.data))
		if _, err := workspace.Apply(t.Context(), d, plan); err == nil {
			t.Fatal("stale plan applied", tc.file)
		}
		if _, err := os.Stat(filepath.Join(d, "contract/fixturev2/client.gen.go")); !os.IsNotExist(err) {
			t.Fatal("partial output")
		}
	}
	for _, file := range []string{"contract/wrong/contract.yaml", "contract/api/contract.yaml", "contract/catalog/contract.yaml", "contract/sub/fixturev2/contract.yaml", "contract/fixturev2/codes.yaml", "contract/fixturev2/client.gen.go"} {
		d := packageProject(t)
		write(t, d, source, []byte(published))
		write(t, d, file, []byte(published))
		if _, err := Plan(t.Context(), d); err == nil {
			t.Fatal("accepted", file)
		}
	}
}
