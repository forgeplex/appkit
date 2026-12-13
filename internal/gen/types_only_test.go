package gen

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTypesOnlyModule(t *testing.T) {
	const spec = `version: 1
package: facts
types:
  - name: Record
    fields:
      - {name: title, type: string}
      - {name: created, type: timestamp}
`
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/facts\n\ngo 1.27\n")
	write("contract.yaml", spec)
	input := filepath.Join(dir, "contract.yaml")
	if err := Contract(input, dir); err != nil {
		t.Fatal(err)
	}
	if err := CheckContract(input, dir); err != nil {
		t.Fatal(err)
	}
	files, err := RenderContract(input)
	if err != nil || len(files) != 1 || !bytes.Contains(files["types.gen.go"], []byte("type Record struct")) || bytes.Contains(files["types.gen.go"], []byte("Service")) {
		t.Fatalf("files %v err %v", files, err)
	}
	write("use_test.go", "package facts_test\nimport \"example.com/facts\"\nvar _ = facts.Record{Title:\"hello\"}\n")
	cmd := exec.Command("go", "test", "-mod=readonly", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	for _, bad := range []string{spec + "methdos: []\n", spec + "---\nversion: 1\n", spec + "mode: full\n", spec + "  - name: Record\n", "version: 1\npackage: facts\n"} {
		if _, err := RenderContractSource("contract.yaml", []byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
