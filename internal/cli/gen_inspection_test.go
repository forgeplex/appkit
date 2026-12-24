package cli

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
)

func TestInspectMigrationReadOnly(t *testing.T) {
	dir := writeDomainRepo(t)
	if err := os.Mkdir(filepath.Join(dir, "contract"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, assembly.APIFile), []byte("version: 1\noperations: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before := expandedCLIContents(t, dir)
	args := []string{"app", "-dir", dir}
	for _, suffix := range [][]string{
		{"-compare", dir}, {"-compare="}, {"-compare-domain", dir}, {"-inspect-migration=false"},
		{"-inspect-migration", "-apply", "digest"}, {"-inspect-migration", "-apply="}, {"-inspect-migration", "-compare="},
		{"-inspect-migration", "-check=false"}, {"-inspect-migration", "-fmt"}, {"-inspect-migration", "-compare-domain", dir},
		{"-inspect-migration", "-target", "worker"}, {"-inspect-migration", "-migrate", "candidate.appkit"},
		{"-inspect-migration", "-report", "json"}, {"-inspect-migration", "extra"},
	} {
		if err := runGen(append(args, suffix...)); err == nil {
			t.Fatalf("accepted %q", suffix)
		}
	}
	for _, suffix := range [][]string{{"-inspect-migration"}, {"-inspect-migration", "-compare", dir}} {
		if err := runGen(append(args, suffix...)); err != nil {
			t.Fatal(err)
		}
	}
	if !maps.Equal(before, expandedCLIContents(t, dir)) {
		t.Fatal("inspection wrote files")
	}
}

func TestRemovedMigrationFlagsNeverWrite(t *testing.T) {
	dir := writeDomainRepo(t)
	if err := os.Mkdir(filepath.Join(dir, "contract"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, assembly.APIFile), []byte("version: 1\noperations: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := assembly.Plan(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	before := expandedCLIContents(t, dir)
	args := []string{"app", "-dir", dir}
	for _, suffix := range [][]string{
		{"-migrate", "candidate.appkit"}, {"-migrate-syntax"}, {"-migrate-syntax=false"},
		{"-apply", "digest"}, {"-apply="}, {"-migrate-syntax", "-apply", "digest"},
		{"-domain", dir, "-migrate", "candidate"}, {"-migrate-http=false"}, {"-tags=special"}, {"-migrate-http", "-check=false"},
		{"-migrate-http", "-fmt"}, {"-migrate-http", "-migrate-syntax"}, {"-migrate-http", "-migrate=a"},
		{"-migrate-http", "-domain=foo"}, {"-migrate-http", "-inspect-migration"}, {"-migrate-http", "-apply="},
		{"-migrate-http", "-tags=-mod=mod"}, {"-migrate-http", "extra"}, {"-migrate-http"},
	} {
		if err := runGen(append(args, suffix...)); err == nil {
			t.Fatalf("accepted %q", suffix)
		}
	}
	if !maps.Equal(before, expandedCLIContents(t, dir)) {
		t.Fatal("changed files")
	}
}
