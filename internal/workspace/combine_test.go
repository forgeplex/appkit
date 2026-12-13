package workspace

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestCombine(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input")
	writeMode(t, input, []byte("initial"), 0600)
	makePlan := func(target string) Plan {
		t.Helper()
		plan, err := BuildPlan(dir, []Change{{Path: "input", Operation: OperationAssert}, {Path: target, Operation: OperationCreate, Content: []byte(target), Mode: 0600}})
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	a, b := makePlan("a"), makePlan("b")
	combined, err := Combine(dir, a, b)
	if err != nil || len(combined.Changes()) != 3 {
		t.Fatalf("combine: %v", err)
	}
	reversed, err := Combine(dir, b, a)
	if err != nil || combined.Digest() != reversed.Digest() {
		t.Fatalf("order changed digest: %v", err)
	}
	if _, err := Combine(dir, a, a); !errors.Is(err, ErrInvalidChange) {
		t.Fatalf("overlap: %v", err)
	}
	writeMode(t, input, []byte("different"), 0600)
	if _, err := Combine(dir, a, b); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale: %v", err)
	}
	if _, err := Combine(dir, a, makePlan("b")); !errors.Is(err, ErrChanged) {
		t.Fatalf("different snapshots: %v", err)
	}
}
