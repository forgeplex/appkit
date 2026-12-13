package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/forgeplex/appkit/internal/scaffold"
	"github.com/forgeplex/appkit/internal/workspace"
)

func TestFixAtomic(t *testing.T) {
	dir := t.TempDir()
	if err := scaffold.Domain(scaffold.Options{Name: "catalog", Dir: dir, WorkflowRef: agentWorkflowRef, NoDatabase: true}, nil); err != nil {
		t.Fatal(err)
	}
	resolve := func(context.Context, string) (string, error) { return agentWorkflowRef, nil }
	gofile := filepath.Join(dir, "internal/catalog/probe.go")
	entry := filepath.Join(dir, "internal/module/module.go")
	manifest := filepath.Join(dir, ".appkit.yml")
	read := func(name string) string {
		t.Helper()
		b, e := os.ReadFile(name)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	initial := read(manifest)
	original := read(entry)
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	put(gofile, "package catalog\nfunc broken(")
	if _, err := fixPlan(t.Context(), dir, "v0.24.0", resolve); err == nil {
		t.Fatal("invalid Go accepted")
	}
	if _, err := os.Stat(entry); !os.IsNotExist(err) {
		t.Fatal("partially wrote entrypoint")
	}
	put(gofile, "package catalog\nconst Name=1\n")
	p, err := fixPlan(t.Context(), dir, "v0.24.0", resolve)
	if err != nil {
		t.Fatal(err)
	}
	put(manifest, initial+"\n")
	if _, err := workspace.Apply(t.Context(), dir, p); err == nil {
		t.Fatal("accepted stale manifest")
	}
	if _, err := os.Stat(entry); !os.IsNotExist(err) {
		t.Fatal("partially applied stale plan")
	}
	put(manifest, initial)
	if _, err := workspace.Apply(t.Context(), dir, p); err != nil {
		t.Fatal(err)
	}
	if read(entry) != original || read(manifest) != initial || read(gofile) != "package catalog\n\nconst Name = 1\n" {
		t.Fatal("unexpected fix output")
	}
	next, err := fixPlan(t.Context(), dir, "v0.24.0", resolve)
	if err != nil || next.SnapshotDigest() != next.FinalDigest() {
		t.Fatalf("non-idempotent: %v", err)
	}
}
