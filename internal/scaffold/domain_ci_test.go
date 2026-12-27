package scaffold

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

// Run the reusable workflow's actual commands, not a second implementation of
// module selection. The file proxy contains only the fixture's tagged versions.
func TestDomainCIModuleIsolation(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("domain-ci runs on a Bash runner")
	}
	type step struct {
		ID       string
		If       string
		Run      string
		Dir      string `yaml:"working-directory"`
		Optional bool   `yaml:"continue-on-error"`
	}
	var wf struct {
		Jobs struct {
			CI struct {
				Env   map[string]string
				Steps []step
			}
		}
	}
	body, err := os.ReadFile(filepath.Join(appkitRoot(t), ".github/workflows/domain-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(body, &wf); err != nil {
		t.Fatal(err)
	}
	job := wf.Jobs.CI
	if job.Env["GOWORK"] != "off" {
		t.Fatal("domain-ci must ignore ambient workspaces")
	}
	steps := make(map[string]step)
	for _, s := range job.Steps {
		if s.ID != "" {
			steps[s.ID] = s
		}
	}
	// gen app covers both the operation catalog and marked contract packages.
	// The standalone generator does not own the managed file headers.
	generation := steps["managed-generation"]
	const managedCheck = `GOWORK=off go run github.com/forgeplex/appkit/cmd/appkit@"$APPKIT_TOOL" gen app -check`
	if generation.Optional || generation.If != "" || strings.TrimSpace(generation.Run) != managedCheck {
		t.Fatal("domain-ci must check all managed outputs using the pinned app generator")
	}
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "gen contract -check") {
			t.Fatal("standalone contract checks reject valid managed headers")
		}
	}
	if steps["scope"].If != "hashFiles('contract/go.mod') != ''" {
		t.Fatal("only repositories containing contract/go.mod need nested checks")
	}
	for id, condition := range map[string]string{
		"published": "steps.tool.outcome == 'success'",
		"nested":    "steps.scope.outcome == 'success'",
		"candidate": "steps.scope.outputs.candidate == 'true'",
	} {
		s := steps[id]
		if s.Optional || s.If != "${{ !cancelled() && "+condition+" }}" {
			t.Fatalf("%s must report its own failures even if a preceding test failed: %s", id, s.If)
		}
		if !strings.Contains(s.Run, "go test -mod=readonly -race -count=1 ./...") {
			t.Fatalf("%s lost the uncached, read-only race test", id)
		}
	}
	const module = "example.test/alpha/contract"
	const mod = "module " + module + "\n\ngo 1.26.0\n"
	const old = "package contract\nfunc Value() int { return 1 }\n"
	const fresh = old + "func Added() int { return 2 }\n"
	proxy, dir := t.TempDir(), filepath.Join(t.TempDir(), "only this domain")
	for v, src := range map[string]string{"v0.1.0": old, "v0.1.1": fresh} {
		writeToolProxyModule(t, proxy, module, v, map[string]string{"go.mod": mod, "api.go": src})
	}
	env := toolMakeEnvironment(map[string]string{
		"GOWORK": job.Env["GOWORK"], "MODULE_LINE": job.Env["MODULE_LINE"],
		"GOENV": "off", "GOTOOLCHAIN": "local", "GOFLAGS": "-modcacherw", "GORACE": "atexit_sleep_ms=0",
		"GOPROXY": (&url.URL{Scheme: "file", Path: filepath.ToSlash(proxy)}).String(),
		"GOSUMDB": "off", "GOPRIVATE": "", "GONOPROXY": "none", "GOVCS": "*:off",
		"GOMODCACHE": t.TempDir(), "GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "Fixture", "GIT_AUTHOR_EMAIL": "fixture@example.test",
		"GIT_COMMITTER_NAME": "Fixture", "GIT_COMMITTER_EMAIL": "fixture@example.test",
	})
	write := func(name, contents string) {
		t.Helper()
		writeToolFixture(t, filepath.Join(dir, name), []byte(contents))
	}
	command := func(binary string, args ...string) string {
		t.Helper()
		out, err := runToolMake(t, binary, dir, env, args...)
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", binary, args, err, out)
		}
		return strings.TrimSpace(out)
	}
	commit := func() string {
		t.Helper()
		command("git", "add", ".")
		command("git", "commit", "-qm", "fixture")
		return command("git", "rev-parse", "HEAD")
	}
	checkScope := func(base string, wantCandidate bool) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "output")
		writeToolFixture(t, file, nil)
		e := append(env, "BASE_SHA="+base, "GITHUB_OUTPUT="+file)
		out, err := runToolMake(t, bash, dir, e, "--noprofile", "--norc", "-eo", "pipefail", "-c", steps["scope"].Run)
		result, readErr := os.ReadFile(file)
		if err != nil || readErr != nil || (strings.TrimSpace(string(result)) == "candidate=true") != wantCandidate {
			t.Fatalf("scope: want candidate=%t, got %q, %v %v\n%s", wantCandidate, result, err, readErr, out)
		}
	}
	check := func(id, want, failure string) {
		t.Helper()
		s := steps[id]
		tmp := t.TempDir()
		e := append(env, "TMPDIR="+tmp)
		out, err := runToolMake(t, bash, filepath.Join(dir, s.Dir), e, "--noprofile", "--norc", "-eo", "pipefail", "-c", s.Run)
		if (err != nil) != (failure != "") || !strings.Contains(out, want) || !strings.Contains(out, failure) {
			t.Fatalf("%s: expected %q, failure %q, got %v\n%s", id, want, failure, err, out)
		}
		t.Logf("%s: %s", id, out)
		if diff := command("git", "status", "--porcelain", "--untracked-files=all"); diff != "" {
			t.Fatalf("%s modified checkout: %s", id, diff)
		}
		if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
			t.Fatalf("%s leaked temporary workspace: %v %v", id, files, err)
		}
	}

	const root = "module example.test/alpha\n\ngo 1.26.0\n"
	const use = "package alpha\nimport c \"example.test/alpha/contract\"\nvar V = c.Value()\n"
	write("go.mod", root)
	write("alpha.go", "package alpha\n")
	write("alpha_test.go", "package alpha\nimport \"testing\"\nfunc TestDomain(t *testing.T) {}\n")
	command("git", "init", "-q")
	commit()
	check("published", "example.test/alpha main", "")

	// The published root can pass even when the separately versioned module fails.
	write("go.mod", root+"\nrequire "+module+" v0.1.0\n")
	write("alpha.go", use)
	write("contract/go.mod", mod)
	write("contract/api.go", old)
	write("contract/api_test.go", "package contract\nimport \"testing\"\nfunc TestAlone(t *testing.T) {t.Fatal(\"nested-only error\")}\n")
	command("go", "mod", "tidy")
	commit()
	tidy := steps["tidy"]
	if tidy.Optional || tidy.If != "" || tidy.Run == "" {
		t.Fatal("mandatory tidy step missing")
	}
	testDomainContractPrefetch(t, bash, env, tidy.Run)
	testDomainTidy(t, bash, dir, proxy, env, tidy.Run)
	if diff := command("git", "status", "--porcelain", "--untracked-files=all"); diff != "" {
		t.Fatalf("tidy modified checkout: %s", diff)
	}
	check("published", module+" v0.1.0", "")
	check("nested", module+" main", "nested-only error")

	write("contract/api_test.go", "package contract\nimport \"testing\"\nfunc TestAlone(t *testing.T) {}\n")
	// A broken local workspace must neither be read nor overwritten by these steps.
	write("go.work", "invalid developer workspace\n")
	write("go.work.sum", "do not overwrite\n")
	base := commit()
	write("alpha.go", use+"var Other = 42\n")
	ordinary := commit()
	checkScope(base, false)

	// Only the candidate provides Added. Re-run the published step afterwards
	// to prove the temporary replacement did not leak across commands.
	write("contract/api.go", fresh)
	write("alpha.go", use+"var Other = c.Added()\n")
	commit()
	check("nested", module+" main", "")
	check("published", module+" v0.1.0", "undefined: c.Added")
	checkScope(ordinary, true)
	check("candidate", module+" v0.1.0 => ", "")
	check("published", module+" v0.1.0", "undefined: c.Added")

	command("go", "mod", "edit", "-require="+module+"@v0.1.1")
	command("go", "mod", "tidy")
	commit()
	check("published", module+" v0.1.1", "")
	write("contract/api.go", old)
	commit()
	checkScope("", true)
	check("candidate", module+" v0.1.1 => ", "undefined: c.Added")

	command("go", "mod", "edit", "-replace="+module+"=./contract")
	commit()
	check("published", module+" v0.1.1 => ./contract", "根模块引用本地目录")
}

// Run the entire tidy step with a cold cache. The proxy serves the sources
// separately from the version metadata that go/packages needs later.
func testDomainContractPrefetch(t *testing.T, bash string, env []string, script string) {
	const root = "github.com/example/alpha"
	const own = root + "/contract"
	const version = "v0.1.1-0.20260905000000-abcdef123456"
	const dep = "example.test/dep"
	const shared = "require " + dep + " v0.1.0\n"
	const require = shared + "\nrequire " + own + " " + version + "\n"
	const block = "require (\n\t" + dep + " v0.1.0\n\t// ( pinned )\n\t" + own + " " + version + "\n)\n"
	const useDep = "import _ \"" + dep + "\"\n"
	proxy := t.TempDir()
	writeToolProxyModule(t, proxy, dep, "v0.1.0", map[string]string{
		"go.mod": "module " + dep + "\n\ngo 1.26.0\n", "dep.go": "package dep\n",
	})
	mod := func(path string) string { return "module " + path + "\n\ngo 1.26.0\n\n" }
	writeToolProxyModule(t, proxy, own, version, map[string]string{
		"go.mod": mod(own) + shared, "api.go": "package contract\n" + useDep,
	})
	for _, tc := range []struct {
		name, repo, nested, lock string
		wantInfo                 int32
		failure                  string
	}{
		{"locked pseudo-version", "example/alpha", own, require, 1, ""},
		{"require block", "example/alpha", own, block, 1, ""},
		{"metadata denied", "example/alpha", own, require, 1, "403 Forbidden"},
		{"no nested module", "example/alpha", "", require, 0, ""},
		{"not required", "example/alpha", own, shared, 0, ""},
		{"different repository", "example/fork", own, require, 0, ""},
		{"different nested path", "example/alpha", root + "/other", require, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, body string) { writeToolFixture(t, filepath.Join(dir, name), []byte(body)) }
			src := "package alpha\n" + useDep
			if tc.lock != shared {
				src += "import _ \"" + own + "\"\n"
			}
			write("go.mod", mod(root)+tc.lock)
			write("alpha.go", src)
			if tc.nested != "" {
				write("contract/go.mod", mod(tc.nested)+shared)
				write("contract/api.go", "package contract\n"+useDep)
			}
			seed := append(env, "GOPROXY="+(&url.URL{Scheme: "file", Path: filepath.ToSlash(proxy)}).String())
			for _, sub := range []string{".", "contract"} {
				if sub == "contract" && tc.nested == "" {
					continue
				}
				if out, err := runToolMake(t, "go", filepath.Join(dir, sub), seed, "mod", "tidy"); err != nil {
					t.Fatalf("seed %s: %v\n%s", sub, err, out)
				}
			}
			for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
				if out, err := runToolMake(t, "git", dir, env, args...); err != nil {
					t.Fatalf("%v: %v\n%s", args, err, out)
				}
			}
			files := http.FileServer(http.Dir(proxy))
			var info atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/@latest") || strings.HasSuffix(r.URL.Path, "/@v/list") {
					t.Errorf("unexpected version lookup: %s", r.URL.Path)
				}
				if strings.HasSuffix(r.URL.Path, ".info") {
					info.Add(1)
					if r.URL.Path != "/"+own+"/@v/"+version+".info" {
						t.Errorf("unexpected metadata request: %s", r.URL.Path)
					}
					if tc.failure != "" {
						http.Error(w, "denied", http.StatusForbidden)
						return
					}
				}
				files.ServeHTTP(w, r)
			}))
			defer srv.Close()
			cold := append(env, "GOMODCACHE="+t.TempDir())
			step := append(cold, "GITHUB_REPOSITORY="+tc.repo, "GH_TOKEN=fixture", "GOPROXY="+srv.URL)
			out, err := runToolMake(t, bash, dir, step, "-c", script)
			if (err != nil) != (tc.failure != "") || !strings.Contains(out, tc.failure) || info.Load() != tc.wantInfo {
				t.Fatalf("metadata requests=%d, err=%v\n%s", info.Load(), err, out)
			}
			if out, err := runToolMake(t, "git", dir, env, "diff", "--exit-code"); err != nil {
				t.Fatalf("tidy rewrote checkout: %v\n%s", err, out)
			}
			if tc.failure == "" && tc.wantInfo != 0 {
				offline := append(cold, "GOPROXY=off")
				out, err := runToolMake(t, "go", dir, offline, "list", "-mod=readonly", "-m", "-f", "{{.Version}}", own)
				if err != nil || strings.TrimSpace(out) != version {
					t.Fatalf("offline version: %v\n%s", err, out)
				}
			}
		})
	}
}

// Serve the fixture through a real proxy. Truncating a successful response
// exercises Go's module download and archive validation with an empty cache.
func testDomainTidy(t *testing.T, bash, dir, proxy string, env []string, script string) {
	env = append(env, "GITHUB_REPOSITORY=example/alpha", "GH_TOKEN=fixture")
	script = "sleep() { :; }\n" + script
	files := http.FileServer(http.Dir(proxy))
	for _, tc := range []struct {
		name      string
		interrupt int32
		requests  int32
		failure   string
	}{
		{"recovered download", 1, 2, ""},
		{"persistent interruption", 3, 3, "unexpected EOF"},
		{"permission denied", 0, 1, "403 Forbidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, ".zip") {
					n := requests.Add(1)
					if tc.interrupt == 0 {
						http.Error(w, "denied", http.StatusForbidden)
						return
					}
					if n <= tc.interrupt {
						w.Header().Set("Content-Length", "100")
						_, _ = w.Write([]byte("short"))
						return
					}
				}
				files.ServeHTTP(w, r)
			}))
			defer srv.Close()
			e := append(env, "GOPROXY="+srv.URL, "GOMODCACHE="+t.TempDir())
			out, err := runToolMake(t, bash, dir, e, "-c", script)
			if (err != nil) != (tc.failure != "") || !strings.Contains(out, tc.failure) || requests.Load() != tc.requests {
				t.Fatalf("archive requests=%d, err=%v\n%s", requests.Load(), err, out)
			}
		})
	}
	// Replay HTTP/2 diagnostics in the nested module only. A mixed failure
	// would falsely pass if the workflow retried it and accepted the next run.
	const failOnce = `go() {
		if [[ "$PWD" == */contract && -n "$DIAGNOSTIC" ]]; then
			echo "$DIAGNOSTIC" >&2
			DIAGNOSTIC=""
			return 1
		fi
		command go "$@"
	}
`
	const interrupted = "go: example.test/app imports\n\texample.test/dep: example.test/dep@v1.0.0: read \"https://proxy.golang.org/example.test/dep/@v/v1.0.0.zip\": stream error: stream ID 227; INTERNAL_ERROR; received from peer"
	for _, extra := range []string{"", "\nverifying example.test/dep: checksum mismatch", "\ndiff current/go.mod tidy/go.mod"} {
		e := append(env, "DIAGNOSTIC="+interrupted+extra)
		out, err := runToolMake(t, bash, dir, e, "-c", failOnce+script)
		if (err != nil) != (extra != "") || !strings.Contains(out, interrupted) {
			t.Fatalf("unexpected result for HTTP/2 interruption with %q: %v\n%s", extra, err, out)
		}
	}
}
