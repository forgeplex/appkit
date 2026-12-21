package acceptance

import (
	"bytes"
	"crypto/sha256"
	"path/filepath"
	"testing"

	"github.com/forgeplex/appkit/internal/gen"
)

// Compile two real SDK packages in an isolated consumer. The same source-level
// optional addition may be accepted or rejected depending on the request.
func TestDownstreamRPCMatrix(t *testing.T) {
	w := newWorkspace(t)
	base := []byte(`version: 1
package: sample
system: probe
methods:
  - name: Greet
    path: /greet
    doc: Record locale presence.
    request: [{name: name, type: string, required: true}]
    response: [{name: message, type: string}]
  - name: Echo
    path: /echo
    doc: Record list presence.
    response: [{name: message, type: string}]
    request:
      - {name: labels, type: "[]string"}
`)
	candidate := append(bytes.Clone(base), []byte("      - {name: extra, type: \"[]string\"}\n")...)
	candidate = bytes.Replace(candidate, []byte("required: true}]"), []byte("required: true}, {name: locale, type: string}]"), 1)
	candidate = bytes.ReplaceAll(candidate, []byte("response: [{name: message, type: string}]"), []byte("response: [{name: message, type: string}, {name: capability, type: string}]"))
	if err := gen.CheckContractCompatibilitySources("base", base, "candidate", candidate); err != nil {
		t.Fatal(err)
	}
	report, err := gen.CompareContractDirections(base, candidate)
	if err != nil || len(report.Directions) != 2 || len(report.Directions[0].Issues) != 0 || len(report.Directions[1].Issues) != 4 {
		t.Fatalf("unexpected static directions: %+v (%v)", report, err)
	}
	for pkg, src := range map[string][]byte{"base": base, "candidate": candidate} {
		t.Logf("fixture %s source sha256=%x", pkg, sha256.Sum256(src))
		input := filepath.Join(w.contracts, pkg+".yaml")
		write(t, input, src)
		if err := gen.Contract(input, filepath.Join(w.contracts, pkg)); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(w.contracts, "matrix_test.go"), render(t, "rpc_matrix_test.go.tmpl", nil))
	out := w.goOK(t, w.contracts, nil, "test", "-mod=mod", "-count=1", "-v", ".")
	if n := bytes.Count(out, []byte("decoded projections matched")); n != 28 {
		t.Fatalf("want seven cases and twenty-eight HTTPS observations, got %d:\n%s", n, out)
	}
	t.Logf("fixture exchanges:\n%s", out)
}
