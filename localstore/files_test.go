//go:build unix

package localstore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceRecovery(t *testing.T) {
	dir := t.TempDir()
	f, err := OpenFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	i, err := f.Prepare(ctx, "a", []byte("initial"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(ctx, "a"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	saved, err := i.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	f, err = OpenFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	i, err = RestoreIntent(saved)
	if err != nil {
		t.Fatal(err)
	}
	other, err := OpenFiles(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Commit(ctx, i); err == nil {
		t.Fatal("cross-workspace replay")
	}
	for range 2 {
		if err := f.Commit(ctx, i); err != nil {
			t.Fatal(err)
		}
	}
	a, err := f.Rename(ctx, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.Rename(ctx, "a", "c")
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, plan := range []FileIntent{a, b} {
		go func() { results <- f.Commit(ctx, plan) }()
	}
	x, y := <-results, <-results
	if (x == nil) == (y == nil) {
		t.Fatal(x, y)
	}
	var copies int
	for _, name := range []string{"b", "c"} {
		if data, e := f.Read(ctx, name); e == nil && string(data) == "initial" {
			copies++
		}
	}
	if copies != 1 {
		t.Fatal(copies)
	}
	if _, err := f.Read(ctx, "a"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../x", "link/x", "/tmp/x"} {
		if _, err := f.Prepare(ctx, bad, []byte("x")); err == nil {
			t.Fatal(bad)
		}
	}
}
