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
	var opts upgradeOptions
	opts.Roots = []string{dir}
	if err := runUpgrade(&out, opts, true, true); !errors.As(err, &exit) || exit.code != 3 || !json.Valid(out.Bytes()) || !bytes.Contains(out.Bytes(), []byte("outside_inputs")) {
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

func TestVizUpgradeBaseline(t *testing.T) {
	dir := t.TempDir()
	body := []byte("module example.org/shared/go\nrequire github.com/forgeplex/appkit v0.25.6\n")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), body, 0600); err != nil {
		t.Fatal(err)
	}
	var opts upgradeOptions
	opts.Contracts = []string{dir}
	var out bytes.Buffer
	if err := runUpgrade(&out, opts, false, false); err != nil {
		t.Fatal(err)
	}
	before := filepath.Join(t.TempDir(), "before.json")
	if err := os.WriteFile(before, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-upgrade", "-contract-root", dir, "-baseline", before}
	if err := runViz(append(args, "-target=v0.25.6", "-strict-new")); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{
		{"-strict"},
		{"-target=v0.25.7", "-strict-new"},
	} {
		var exit *agentExit
		if err := runViz(append(args, flags...)); !errors.As(err, &exit) || exit.code != 3 {
			t.Fatal(flags, err)
		}
	}
	for _, flags := range [][]string{
		{"-baseline="}, {"-target=v0.25.6"}, {"-strict-new"}, {"-contract-root", dir},
		{"-upgrade", "-strict-new"}, {"-upgrade", "-baseline="}, {"-upgrade", "-contract-root="},
		append(args, "-strict-new", "-strict"),
	} {
		if err := runViz(flags); err == nil {
			t.Fatal(flags)
		}
	}
}
