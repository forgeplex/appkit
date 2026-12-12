package acceptance

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/gen"
)

// Each row has one MVS-selected contract in the local build, plus independent
// generated client/server packages on the wire. The service source and the
// consumer assertions are identical across transports. No transport shim.
func TestContractVersionMatrix(t *testing.T) {
	type version struct {
		version  string
		additive bool
		hash     string
	}
	base := version{"v0.1.0", false, "3e4e9f89ea82d1bb0caa5ba724cf93a01d1b82a36dd2c7011e7786d8ac3bfb02"}
	next := version{"v0.1.1", true, "6c3088fdac68d6b2a21fa175006cf3eedfc7e53c7da3c061b506fcea5e430f85"}
	for _, pair := range [][2]version{{base, base}, {base, next}, {next, base}, {next, next}} {
		client, server := pair[0], pair[1]
		t.Run("client-"+client.version+"_server-"+server.version, func(t *testing.T) {
			w := newWorkspace(t)
			dir := t.TempDir()
			w.module(t, w.reusable, "example.test/reusable", "", server.version)
			w.module(t, dir, "example.test/compat", server.version, client.version)
			selected := client
			if server.additive {
				selected = server
			}
			for _, item := range []struct {
				pkg string
				v   version
			}{
				{"client", client}, {"server", server}, {"sample", selected},
			} {
				root := dir
				if item.pkg == "sample" {
					root = w.contracts
				}
				input := filepath.Join(root, item.pkg+".yaml")
				schema := render(t, "contract.yaml.tmpl", contractShape{Additive: item.v.additive, Matrix: true})
				write(t, input, schema)
				actual := fmt.Sprintf("%x", sha256.Sum256(schema))
				if actual != item.v.hash {
					t.Fatalf("pinned %s input changed: %s", item.v.version, actual)
				}
				t.Logf("%s=%s sha256=%s", item.pkg, item.v.version, actual)
				if err := gen.Contract(input, filepath.Join(root, item.pkg)); err != nil {
					t.Fatal(err)
				}
			}
			if !client.additive && server.additive {
				if err := gen.CheckContractCompatibility(filepath.Join(dir, "client.yaml"), filepath.Join(dir, "server.yaml")); err != nil {
					t.Fatal(err)
				}
			}
			for _, impl := range []struct{ dst, model string }{
				{w.reusable, "example.test/contracts/sample"},
				{filepath.Join(dir, "receiver"), "example.test/compat/server"},
			} {
				write(t, filepath.Join(impl.dst, "probe.go"), render(t, "matrix_service.go.tmpl", struct {
					Model string
					New   bool
				}{impl.model, server.additive}))
			}
			write(t, filepath.Join(dir, "matrix_test.go"), render(t, "matrix_client_test.go.tmpl", struct{ ClientNew, ServerNew bool }{client.additive, server.additive}))
			// Force the package graph to load before asking about selected
			// modules. A lazy -m query alone can report only the direct pin.
			w.goOK(t, dir, nil, "list", "-deps", "-test", "-mod=mod", ".")
			graph := strings.TrimSpace(string(w.goOK(t, dir, nil, "list", "-mod=readonly", "-m", "-f", "{{.Path}} {{.Version}}", "example.test/contracts")))
			if graph != "example.test/contracts "+selected.version {
				t.Fatalf("MVS mismatch: %s", graph)
			}
			logs := w.goOK(t, dir, nil, "test", "-v", "-mod=readonly", "-count=1", ".")
			for _, binding := range []string{"local", "https"} {
				want := "matrix " + binding + " passed"
				if !bytes.Contains(logs, []byte(want)) {
					t.Fatalf("missing %s: %s", want, logs)
				}
				t.Logf("%s %s", graph, want)
			}
			if client.additive && !server.additive {
				// Explicitly pin the old model under new source. A compiler
				// failure here is separate from an old server ignoring a tag.
				write(t, filepath.Join(dir, "pin.go"), []byte("package compat\nimport old \"example.test/compat/server\"\nvar _ = old.EchoRequest{Tag:\"new\"}\n"))
				output, err := w.goCommand(t, dir, nil, "build", "-mod=readonly", ".")
				if err == nil || !bytes.Contains(output, []byte("unknown field Tag")) {
					t.Fatalf("pin: %v %s", err, output)
				}
				t.Log("old model + new caller source rejected: unknown field Tag")
			}
		})
	}
}
