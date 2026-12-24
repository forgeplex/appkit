package agentplan

import (
	"errors"
	"path"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/workspace"
	"github.com/forgeplex/appkit/ruleset"
)

func fixtureModule(t *testing.T, root, dir, name string) {
	t.Helper()
	const dep = frameworkpin.Root
	put(t, root, path.Join(dir, "go.mod"), "module "+name+"\nrequire "+dep+" v0.1.0\n")
	put(t, root, path.Join(dir, "go.sum"), dep+" v0.1.0 h1:previous\n"+dep+" v0.1.0/go.mod h1:previousmod\n")
}

func upgradeTarget() frameworkpin.Target {
	return frameworkpin.Target{Version: "v0.1.1", Commit: testWorkflowRef, Modules: map[string]frameworkpin.Sums{frameworkpin.Root: {Zip: "h1:new", Mod: "h1:newmod"}}}
}

func TestUpgradeUsesSyncAndOneAtomicPlan(t *testing.T) {
	ctx := t.Context()
	root := domain(t)
	t.Setenv("PATH", t.TempDir())
	fixtureModule(t, root, ".", "example.com/sample")
	fixtureModule(t, root, "contract", "example.com/sample/contract")
	fixtureModule(t, root, "unrelated", "example.com/other")
	const handwritten = "contract/generation_test.go"
	const pin = `"github.com/forgeplex/appkit/cmd/appkit@v0.1.0"`
	put(t, root, handwritten, pin)
	put(t, root, "unrelated/ignore.go", pin)
	put(t, root, ".github/workflows/extra.yml", "if: github.event.pull_request.number == 1\n")
	original, err := SyncPinned(ctx, root, "v0.1.0", strings.Repeat("1", 40))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.Apply(ctx, root, original); err != nil {
		t.Fatal(err)
	}
	target := upgradeTarget()
	plan, notes, err := upgrade(ctx, root, nil, target)
	if err != nil || len(notes) != 2 || !strings.Contains(notes[0], "extra.yml") || !strings.Contains(notes[1], handwritten) {
		t.Fatal(notes, err)
	}
	var updates int
	for _, c := range plan.Changes() {
		if c.Operation == workspace.OperationAssert {
			continue
		}
		if c.Operation != workspace.OperationUpdate || c.Path == handwritten || strings.HasPrefix(c.Path, "unrelated/") {
			t.Fatal(c)
		}
		updates++
	}
	if updates != 7 {
		t.Fatal(plan.Changes())
	}
	put(t, root, handwritten, pin+" // local edit\n")
	if _, err := workspace.Apply(ctx, root, plan); !errors.Is(err, workspace.ErrChanged) {
		t.Fatal(err)
	}
	put(t, root, handwritten, pin)
	again, _, err := upgrade(ctx, root, nil, target)
	if err != nil || again.Digest() != plan.Digest() {
		t.Fatalf("partial write or unstable digest: %v", err)
	}
	for _, want := range []workspace.ApplyDisposition{workspace.ApplyCommitted, workspace.ApplyReplayed} {
		if got, err := workspace.Apply(ctx, root, plan); err != nil || got.Disposition != want {
			t.Fatal(got, err)
		}
	}
	if err := ruleset.CheckPinned(root, target.Version, target.Commit); err != nil {
		t.Fatal(err)
	}
	post, _, err := upgrade(ctx, root, nil, target)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range post.Changes() {
		if c.Operation != workspace.OperationAssert {
			t.Fatal(c)
		}
	}
	put(t, root, ".github/workflows/ci.yml", "# custom\n")
	if _, _, err := upgrade(ctx, root, nil, target); !errors.Is(err, workspace.ErrChanged) {
		t.Fatal(err)
	}
}

func TestUpgradeExplicitScope(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"api/contract", "server", "other"} {
		fixtureModule(t, root, dir, "example.com/"+dir)
	}
	target := upgradeTarget()
	plan, _, err := upgrade(t.Context(), root, []string{"server", "api/contract"}, target)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range plan.Changes() {
		if !strings.HasPrefix(c.Path, "server/") && !strings.HasPrefix(c.Path, "api/contract/") {
			t.Fatal(c)
		}
	}
	fixtureModule(t, root, "server/contract", "example.com/foreign/contract")
	for _, dirs := range [][]string{nil, {"other", "other"}, {"../outside"}, {"server"}, {"server//sub"}} {
		if _, _, err := upgrade(t.Context(), root, dirs, target); err == nil {
			t.Fatalf("accepted %v", dirs)
		}
	}
}
