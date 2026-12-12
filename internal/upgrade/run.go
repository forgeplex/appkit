package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/forgeplex/appkit/internal/archcheck"
	"golang.org/x/mod/semver"
)

type runner struct {
	ctx      context.Context
	env      []string
	dbScript string
	pg       string
}

// exec.CommandContext resolves a bare command against the caller's PATH
// before Cmd.Env is set. Use the report's toolchain for every Go invocation.
func goBinary() string {
	return filepath.Join(runtime.GOROOT(), "bin", "go")
}

func newRunner(ctx context.Context, home string) (runner, error) {
	r := runner{ctx: ctx}
	cmd := exec.CommandContext(ctx, goBinary(), "env", "GOMODCACHE", "GOCACHE", "GOPATH", "GOVERSION")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off")
	out, err := cmd.Output()
	if err != nil {
		return r, err
	}
	v := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(v) != 4 || v[3] != runtime.Version() {
		return r, fmt.Errorf("expected Go caches and toolchain %s", runtime.Version())
	}
	r.dbScript, err = filepath.Abs("scripts/test-db-local.sh")
	if err != nil {
		return r, err
	}
	if _, err = os.Stat(r.dbScript); err != nil {
		return r, fmt.Errorf("run from the AppKit repository root")
	}
	bin := os.Getenv("APPKIT_POSTGRES_BIN")
	if bin == "" {
		return r, fmt.Errorf("set APPKIT_POSTGRES_BIN to a PostgreSQL server bin directory")
	}
	r.env = []string{
		"PATH=" + runtime.GOROOT() + "/bin:/usr/bin:/bin:/usr/sbin:/sbin",
		"GOMODCACHE=" + v[0], "GOCACHE=" + v[1], "GOPATH=" + v[2],
		"GOPROXY=file://" + v[0] + "/cache/download", "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local",
		"GONOSUMDB=github.com/forgeplex/*", "HOME=" + home, "LC_ALL=C",
	}
	pg := exec.CommandContext(ctx, filepath.Join(bin, "postgres"), "--version")
	pg.Env = r.env
	version, err := pg.Output()
	r.pg = strings.TrimSpace(string(version))
	r.env = append(r.env, "APPKIT_POSTGRES_BIN="+bin)
	return r, err
}

type result struct {
	Status  string
	Tests   int      `json:",omitempty"`
	Skipped []string `json:",omitempty"`
	Failed  []string `json:",omitempty"`
}

// Subprocess output can contain credentials, command lines and application
// data. Only emit the fixed command and structured verdicts; timing goes to
// stderr, never into the deterministic plan.
func (r runner) run(dir string, phase string, args ...string) ([]byte, result) {
	program := args[0]
	if program == "go" {
		program = goBinary()
	}
	cmd := exec.CommandContext(r.ctx, program, args[1:]...)
	cmd.Dir = dir
	cmd.Env = r.env
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	start := time.Now()
	out, err := cmd.Output()
	check := result{Status: "pass"}
	if err != nil {
		check.Status = "fail"
		messages := string(out) + diagnostic.String()
		for _, hint := range []string{"module lookup disabled", "reading file://", "no such file or directory", "cannot find module providing package", "verifying module", "no matching versions", "connection refused", "Missing PostgreSQL", "initdb: error"} {
			if strings.Contains(messages, hint) {
				check.Status = "unavailable"
				break
			}
		}
	}
	if args[0] == "bash" {
		check = countTests(check, out)
	}
	fmt.Fprintf(os.Stderr, "%s %s %s\n", phase, check.Status, time.Since(start).Round(time.Millisecond))
	return out, check
}

func countTests(check result, out []byte) result {
	for line := range bytes.SplitSeq(out, []byte("\n")) {
		var e struct{ Action, Package, Test string }
		if json.Unmarshal(line, &e) != nil || e.Test == "" {
			continue
		}
		// Subtest labels can be generated from request parameters.
		e.Test, _, _ = strings.Cut(e.Test, "/")
		switch e.Action {
		case "pass":
			check.Tests++
		case "skip":
			check.Skipped = append(check.Skipped, e.Package+"."+e.Test)
		case "fail":
			check.Failed = append(check.Failed, e.Package+"."+e.Test)
		}
	}
	slices.Sort(check.Skipped)
	slices.Sort(check.Failed)
	if check.Tests == 0 && check.Status == "pass" {
		check.Status = "no-tests"
	}
	return check
}

type execution struct {
	Modules                        map[string]moduleInfo
	Checks                         map[string]result
	CLI, Workflow, Lint, Generator string
}

func (r runner) lane(root, version string, upgrade bool, cfg *archcheck.Config) (execution, error) {
	e := execution{Modules: map[string]moduleInfo{}, Checks: map[string]result{}}
	lane := "original"
	if upgrade {
		lane = "upgrade"
	}
	step := func(dir, name string, args ...string) (string, bool) {
		data, res := r.run(dir, lane+" "+name, args...)
		e.Checks[name] = res
		return strings.TrimSpace(string(data)), res.Status == "pass"
	}
	if !release(version) {
		return e, fmt.Errorf("need pinned AppKit release")
	}
	cli := func(name string, args ...string) bool {
		out, ok := step(root, name, append([]string{"go", "run", appkit + "/cmd/appkit@" + version}, args...)...)
		if name == "version" && ok && out != version {
			e.Checks[name] = result{Status: "unexpected-version"}
			return false
		}
		return ok
	}
	if !cli("version", "version") {
		return e, nil
	}
	e.CLI = version
	e.Generator = appkit + "/cmd/appkit@" + version
	if cfg.Kind == archcheck.KindDomain {
		out, ok := step(root, "workflow source", "go", "mod", "download", "-json", appkit+"@"+version)
		var meta struct{ Origin struct{ Hash string } }
		if !ok || json.Unmarshal([]byte(out), &meta) != nil || !revision.MatchString(meta.Origin.Hash) {
			e.Checks["workflow source"] = result{Status: "unavailable"}
			return e, nil
		}
		e.Workflow = meta.Origin.Hash
		e.Lint = appkit + "/lint@" + version
	}
	var nested string
	for _, scope := range []string{"contract", "."} {
		dir := filepath.Join(root, scope)
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); os.IsNotExist(err) && scope == "contract" {
			continue
		}
		mod, err := readModule(dir)
		if err != nil {
			return e, err
		}
		e.Modules[scope] = mod
		if scope == "contract" {
			nested = mod.Name
		}
		key := scope + "/"
		if len(mod.Replacements) > 0 {
			e.Checks[key+"formal"] = result{Status: "blocked-replacements"}
			continue
		}
		if upgrade && mod.AppKit != "" {
			args := []string{"go", "mod", "edit"}
			for _, dep := range []string{appkit, appkit + "/cache/redis", appkit + "/lint"} {
				if _, ok := mod.Dependencies[dep]; ok {
					args = append(args, "-require="+dep+"@"+version)
				}
			}
			if _, ok := step(dir, key+"pin", args...); !ok {
				continue
			}
			if _, ok := step(dir, key+"tidy", "go", "mod", "tidy"); !ok {
				continue
			}
			mod, err = readModule(dir)
			if err != nil {
				return e, err
			}
			e.Modules[scope] = mod
		}
		if mod.AppKit != "" {
			resolved, ok := step(dir, key+"resolve", "go", "list", "-mod=readonly", "-m", "-f", "{{.Version}}", appkit)
			if !ok {
				continue
			}
			if resolved != mod.AppKit || ((upgrade || scope == ".") && resolved != version) {
				e.Checks[key+"resolve"] = result{Status: "unexpected-version"}
				continue
			}
		}
		if scope == "." {
			if upgrade && cfg.Kind == archcheck.KindDomain {
				cli("sync", "sync", "-workflow-ref", e.Workflow)
			}
			if upgrade && cfg.Project != nil {
				cli("generate", "gen", "app")
				// Reproduce the target generator, never run the consumer Makefile.
				if cfg.Project.Kind == "domain" && cfg.Project.Postgres && semver.Compare(version, "v0.21.0") >= 0 {
					cli("sqlc", "gen", "sqlc")
				}
			}
			cli("architecture", "check")
			if cfg.Kind == archcheck.KindDomain {
				step(dir, "lint", "go", "run", appkit+"/lint/cmd/appkit-lint@"+version, "./...")
			}
		}
		step(dir, key+"build", "go", "build", "-mod=readonly", "./...")
		test := func(key string) {
			step(dir, key, "bash", r.dbScript, "bash", "-c", `cd "$1" && exec go test -mod=readonly -race -json -count=1 ./...`, "_", dir)
		}
		test(key + "test")
		// This last run is explicitly local, and never overwrites formal results.
		if scope == "." && nested != "" && mod.Dependencies[nested] != "" {
			original, err := os.ReadFile(filepath.Join(dir, "go.mod"))
			if err != nil {
				return e, err
			}
			if _, ok := step(dir, "candidate/pin", "go", "mod", "edit", "-replace="+nested+"=./contract"); ok {
				test("candidate/test")
			}
			if err = os.WriteFile(filepath.Join(dir, "go.mod"), original, 0644); err != nil {
				return e, err
			}
		}
	}
	return e, nil
}

func release(v string) bool {
	return semver.IsValid(v) && semver.Canonical(v) == v && semver.Prerelease(v) == ""
}
