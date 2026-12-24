package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/workspace"
)

func TestReportedGoIsUsedForSubprocesses(t *testing.T) {
	// The caller's PATH may point to an older go binary that started this
	// tool via automatic toolchain switching. Reproduce with no go on PATH.
	t.Setenv("PATH", t.TempDir())
	// go env GOVERSION needs no home or caches. A temporary HOME lets Go
	// telemetry create files asynchronously while TempDir is being removed.
	r := runner{ctx: t.Context(), env: []string{"GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local"}}
	out, result := r.run(t.TempDir(), "toolchain", "go", "env", "GOVERSION")
	if result.Status != "pass" || strings.TrimSpace(string(out)) != runtime.Version() {
		t.Fatalf("report=%s, subprocess=%q status=%v", runtime.Version(), out, result.Status)
	}
}

func TestTwoPinnedInputsAndConflict(t *testing.T) {
	for _, name := range []string{"db", "types"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			git := func(args ...string) string {
				out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=example@example.test", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("git: %s", out)
				}
				return strings.TrimSpace(string(out))
			}
			write := func(path, body string) {
				if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
			}
			git("init", "-q")
			write("go.mod", "module example.test/"+name+"\nrequire "+appkit+" v0.20.0\n")
			write("sample.go", "package "+name)
			write(".env", "must-not-be-copied")
			if name == "db" {
				write("data.sql", "SELECT 1\n")
			}
			git("add", "-f", ".")
			git("commit", "-qm", "baseline")
			commit := git("rev-parse", "HEAD")
			p := report{Commit: commit, Target: "v0.20.0"}
			for i := 0; i < 2; i++ {
				cp := t.TempDir()
				if err := checkout(t.Context(), dir, commit, cp); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(cp, ".env")); !os.IsNotExist(err) {
					t.Fatal("unexpected .env")
				}
				s, err := snapshot(cp)
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					p.Input = s.Digest()
				} else if p.Input != s.Digest() {
					t.Error("input changed between copies")
				}
			}
			check := func(changed bool) {
				err := verify(t.Context(), dir, commit, p.Target, p)
				if (changed && !errors.Is(err, workspace.ErrChanged)) || (!changed && err != nil) {
					t.Fatalf("changed %t: %v", changed, err)
				}
			}
			check(false)
			write("new.go", "package "+name)
			check(true)
			if err := os.Remove(filepath.Join(dir, "new.go")); err != nil {
				t.Fatal(err)
			}
			write("sample.go", "changed")
			check(true)
			write("sample.go", "package "+name)
			check(false)
			git("commit", "--allow-empty", "-qm", "next")
			check(true)
		})
	}
}

func TestIndependentVerdicts(t *testing.T) {
	measure := func() []byte {
		p := report{
			Original: execution{Checks: map[string]result{"build": {Status: "pass"}, "test": {Status: "fail", Failed: []string{"old"}}}},
			Upgrade:  execution{Checks: map[string]result{"build": {Status: "fail"}, "candidate/test": {Status: "pass"}, "test": {Status: "fail", Failed: []string{"new", "old"}}, "lint": {Status: "unavailable"}}},
		}
		p.compare()
		if !reflect.DeepEqual(p.Regressions, []string{"build", "test: new"}) || len(p.Existing) != 1 || len(p.Unverified) != 2 {
			t.Fatalf("%+v", p)
		}
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if !bytes.Equal(measure(), measure()) {
		t.Fatal("non-deterministic output")
	}
	r := countTests(result{Status: "pass"}, []byte("database output\n"+`{"Test":"TestSkip","Action":"skip","Output":"not in report"}`))
	if r.Status != "no-tests" || len(r.Skipped) != 1 {
		t.Fatal(r)
	}
}

func TestRejectArchiveLinkAndReplacement(t *testing.T) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Name: "main.go", Typeflag: tar.TypeSymlink, Linkname: "outside.go"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if unpack(&b, t.TempDir()) == nil {
		t.Fatal("link accepted")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/sample\nreplace example.test/x => ../private\n"), 0644); err != nil {
		t.Fatal(err)
	}
	m, err := readModule(dir)
	if err != nil || !reflect.DeepEqual(m.Replacements, []string{"example.test/x => <local>"}) {
		t.Fatalf("%v %v", m, err)
	}
	for _, s := range []string{"v0.2", "latest", "v0.1.0-dev", "v0.1.0+devel"} {
		if frameworkpin.Release(s) {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestReviewedDSLInputs(t *testing.T) {
	for name, want := range map[string]bool{"contract/alpha.appkit": true, "http/ops.appkit": true, "deploy/other.appkit": false, "vendor/contract/other.appkit": false, ".env.appkit": false} {
		if source(name) != want {
			t.Error(name)
		}
	}
}
