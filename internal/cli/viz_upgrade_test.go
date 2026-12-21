package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestVizUpgrade(t *testing.T) {
	dir := t.TempDir()
	mod := []byte("module example.org/shop\nrequire example.org/cart/contract v0.2.1\n")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), mod, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	var exit *agentExit
	if err := runUpgrade(&out, []string{dir}, true, true); !errors.As(err, &exit) || exit.code != 3 || !json.Valid(out.Bytes()) || !bytes.Contains(out.Bytes(), []byte("outside_inputs")) {
		t.Fatal(err, out.String())
	}
	if err := runViz([]string{"-upgrade", "-root", dir}); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"-lint", "-events", "argument", "-changed", "-addr=:0", "-explain=cart.Get"} {
		if err := runViz([]string{"-upgrade", "-root", dir, flag}); err == nil {
			t.Fatal(flag)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil || !bytes.Equal(got, mod) {
		t.Fatal("go.mod changed")
	}
}
