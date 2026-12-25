package releasetest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the actual recipe in an isolated repository, including a failed update
// where the third ref already belongs to another release.
func TestMakeTagCreatesOneAnnotatedSet(t *testing.T) {
	const message = "发布示例\n\n实质变更：校验字段并迁移调用方。\n"
	for _, collision := range []bool{false, true} {
		name := "success"
		if collision {
			name = "existing-redis-tag"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, file := range []string{"Makefile", "scripts/release-tags.sh"} {
				data, err := os.ReadFile(filepath.Join("..", "..", file))
				if err != nil {
					t.Fatal(err)
				}
				dest := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(dest, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			run := func(ok bool, args ...string) string {
				t.Helper()
				cmd := exec.CommandContext(ctx, args[0], args[1:]...)
				cmd.Dir = dir
				cmd.Env = releaseEnvironment("C")
				out, err := cmd.CombinedOutput()
				if (err == nil) != ok || ctx.Err() != nil {
					t.Fatalf("%v: %v\n%s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git := func(args ...string) string {
				t.Helper()
				return run(true, append([]string{"git"}, args...)...)
			}
			git("init", "-q")
			git("commit", "--allow-empty", "-qm", "before")
			git("tag", "-a", "v0.24.0", "-m", "before")
			if collision {
				git("tag", "cache/redis/v0.25.0")
			}
			before := git("show-ref", "--tags")
			git("commit", "--allow-empty", "-qm", "candidate")
			create := func(version, body string, ok bool) {
				t.Helper()
				file := filepath.Join(dir, "release notes.md")
				if err := os.WriteFile(file, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				run(ok, "make", "-s", "tag", "VERSION="+version, "MSG="+file)
				if !ok && git("show-ref", "--tags") != before {
					t.Fatal("failed release changed refs")
				}
			}
			create("v0.25.0", "missing migration notes", false)
			create("v0.25.0-bad", message, false)
			create("v0.25.0", message, !collision)
			if collision {
				return
			}
			for _, tag := range []string{"v0.25.0", "lint/v0.25.0", "cache/redis/v0.25.0"} {
				if git("cat-file", "-t", tag) != "tag" || git("rev-parse", tag+"^{}") != git("rev-parse", "HEAD") {
					t.Fatalf("wrong object for %s", tag)
				}
				raw := git("cat-file", "tag", tag)
				head, body, ok := strings.Cut(raw, "\n\n")
				if !ok || !strings.Contains(head, "\ntag "+tag+"\n") || body != strings.TrimSpace(message) {
					t.Fatalf("unexpected tag %s: %s", tag, raw)
				}
			}
			before = git("show-ref", "--tags")
			create("v0.25.0", message, false)
			run(true, "make", "-s", "changelog")
			data, err := os.ReadFile(filepath.Join(dir, "CHANGELOG.md"))
			if err != nil || strings.Count(string(data), message) != 1 {
				t.Fatalf("release notes must appear exactly once: %v\n%s", err, data)
			}
			create("v0.25.1-rc.1", "rc notes", true)
		})
	}
}
