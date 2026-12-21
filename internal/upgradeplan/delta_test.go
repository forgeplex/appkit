package upgradeplan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/contracttest"
	"github.com/forgeplex/appkit/internal/frameworkpin"
)

func baseline(t *testing.T, r Report) string {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "report.json", string(data))
	return filepath.Join(dir, "report.json")
}

func TestStandaloneContract(t *testing.T) {
	for _, name := range []string{contract, "example.org/shared/go"} {
		dir, api := t.TempDir(), t.TempDir()
		write(t, dir, "go.mod", "module "+shop+"\nrequire "+name+" v0.8.1\n")
		write(t, api, "go.mod", "module "+name+"\n")
		write(t, api, "rpc/service.go", rpc)
		contracttest.Pin(t, dir, name, "v0.8.1", map[string]string{"rpc/service.go": rpc})
		t.Setenv("PATH", t.TempDir())
		in := Inputs{Roots: []string{dir}, Contracts: []string{api}}
		r, err := Inspect(t.Context(), in)
		if err != nil || r.NeedsReview || len(r.Modules) != 2 || len(r.Dependencies) != 1 || r.Dependencies[0].Baseline != "zip_matches_go_sum" || r.Dependencies[0].Packages[0].Status != "same" {
			t.Fatal(r, err)
		}
		write(t, api, "child/go.mod", "module "+name+"/child\n")
		if _, err := Inspect(t.Context(), in); err == nil {
			t.Fatal("nested module ignored")
		}
	}
	dir := fixture(t)
	if _, err := Inspect(t.Context(), Inputs{Roots: []string{dir}, Contracts: []string{filepath.Join(dir, "contract")}}); err == nil {
		t.Fatal("duplicate nested contract")
	}
}

func TestTargetChecksOnlyDeclaredPins(t *testing.T) {
	const root = frameworkpin.Root
	dir := t.TempDir()
	in := Inputs{Roots: []string{dir}, Target: "v0.25.6"}
	get := func(extra string) Report {
		t.Helper()
		write(t, dir, "go.mod", "module "+domain+"\n"+extra)
		r, err := Inspect(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	t.Setenv("PATH", t.TempDir())
	main := "require " + root + " v0.25.6\n"
	lint := "require " + root + "/lint v0.25.6 // indirect\n"
	wrong := get(main + lint + "require " + root + "/cache/redis v0.25.5\n")
	if !wrong.NeedsReview || len(wrong.Modules[0].Pins) != 3 || !slices.Equal(wrong.Modules[0].Issues, []string{"target_mismatch " + root + "/cache/redis"}) {
		t.Fatal(wrong)
	}
	for _, r := range []Report{wrong, get(""), get(main + "replace " + root + " => ../dev\n")} {
		if err := r.Compare(baseline(t, r)); err != nil || len(r.Delta.Added) != 0 || !r.NeedsNewReview() {
			t.Fatal("waived wrong target", r, err)
		}
	}
	ok := get(main + lint + "require " + root + "/cache/redis v0.25.6\n")
	if err := ok.Compare(baseline(t, wrong)); err != nil || ok.NeedsReview || ok.NeedsNewReview() || len(ok.Delta.Resolved) != 1 {
		t.Fatal("fixed pin", ok, err)
	}
	drop := get(main)
	if err := drop.Compare(baseline(t, wrong)); err != nil || !drop.NeedsNewReview() || len(drop.Delta.Lost) != 2 || len(drop.Delta.Resolved) > 0 {
		t.Fatal("lost pin", drop, err)
	}
	old := get(main)
	old.Modules[0].Pins = nil // before pins/target were available
	old.Target = ""
	if err := drop.Compare(baseline(t, old)); err != nil || drop.NeedsNewReview() {
		t.Fatal("legacy report", drop, err)
	}
	in.Target = ""
	skipped := get(main + lint + "require " + root + "/cache/redis v0.25.5\n")
	if err := skipped.Compare(baseline(t, wrong)); err != nil || len(skipped.Delta.Resolved) > 0 || !slices.Equal(skipped.Delta.Lost, []string{"target"}) {
		t.Fatal(skipped.Delta, err)
	}
	in.Target = "v0.25.6-rc.1"
	if _, err := Inspect(t.Context(), in); err == nil {
		t.Fatal("invalid target")
	}
}

func TestReviewDelta(t *testing.T) {
	dir := fixture(t)
	edit := func(body string) Report {
		write(t, dir, "contract/rpc/service.go", body)
		return inspect(t, dir)
	}
	change := strings.Replace(rpc, "(int)", "(string)", 1)
	base := baseline(t, edit(change))
	check := func(r Report, added, existing, resolved int, lost bool) {
		t.Helper()
		if err := r.Compare(base); err != nil {
			t.Fatal(err)
		}
		d := r.Delta
		if len(d.Added) != added || len(d.Existing) != existing || len(d.Resolved) != resolved || (len(d.Lost) > 0) != lost || r.NeedsNewReview() != (lost || added > 0) || r.NeedsReview != (lost || added+existing > 0) {
			t.Fatalf("unexpected review state %+v, delta %+v", r, d)
		}
	}
	check(inspect(t, dir), 0, 2, 0, false)
	// Same package, same method, same status, different signature.
	check(edit(strings.Replace(rpc, "(int)", "(bool)", 1)), 1, 1, 0, false)
	check(edit(rpc), 0, 0, 2, false)
	check(edit("not Go"), 1, 0, 0, true)
	check(edit(change), 0, 2, 0, false)
	t.Setenv("APPKIT_CONTRACT_CACHE", t.TempDir())
	check(inspect(t, dir), 1, 0, 0, true)
	other := t.TempDir()
	write(t, other, "go.mod", "module "+shop+"\n")
	check(inspect(t, other), 0, 0, 0, true)
}

func TestRejectInvalidReports(t *testing.T) {
	r := inspect(t, fixture(t))
	data, _ := json.Marshal(r)
	good := string(data)
	cases := []string{
		"{}", good + "{}", strings.Replace(good, "{", `{"scope":"explicit_roots_only",`, 1),
		strings.Replace(good, `,"needs_review":false`, "", 1),
		strings.Replace(good, `"mvs":"not_verified"`, `"mvs":"ok"`, 1),
		strings.Replace(good, `"same"`, `"bogus"`, 1),
		strings.Replace(good, `"zip_matches_go_sum"`, `"unverified"`, 1),
	}
	dir := t.TempDir()
	for _, body := range cases {
		write(t, dir, "bad.json", body)
		if err := r.Compare(filepath.Join(dir, "bad.json")); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
	for _, edit := range []func(*Report){
		func(b *Report) { b.Modules = append(b.Modules, b.Modules[0]) },
		func(b *Report) { b.Waves = nil },
		func(b *Report) { b.Dependencies = append(b.Dependencies, b.Dependencies[0]) },
		func(b *Report) {
			b.Dependencies[0].Packages = append(b.Dependencies[0].Packages, b.Dependencies[0].Packages[0])
		},
	} {
		var b Report
		if err := json.Unmarshal(data, &b); err != nil {
			t.Fatal(err)
		}
		edit(&b)
		if err := r.Compare(baseline(t, b)); err == nil {
			t.Fatalf("accepted %+v", b)
		}
	}
	link := filepath.Join(dir, "baseline")
	if err := os.Symlink(baseline(t, r), link); err != nil {
		t.Fatal(err)
	}
	if err := r.Compare(link); err == nil {
		t.Fatal("read symlink")
	}
}

func TestUnverifiedContractChanges(t *testing.T) {
	for _, mode := range []string{"no_consumer_pin", "no_cache", "go_changed", "unverified"} {
		t.Run(mode, func(t *testing.T) {
			dir := fixture(t)
			var prefix string
			switch mode {
			case "no_consumer_pin":
				write(t, dir, "go.mod", "module "+domain+"\n")
			case "no_cache":
				t.Setenv("APPKIT_CONTRACT_CACHE", t.TempDir())
			case "unverified":
				prefix = "//go:build linux\n\n"
			}
			edit := func(typ string) Report {
				write(t, dir, "contract/rpc/service.go", prefix+rpc+"type Item struct{ ID "+typ+" }\n")
				return inspect(t, dir)
			}
			before := edit("int")
			old := baseline(t, before)
			for i := range before.Modules {
				before.Modules[i].Source = ""
			}
			for _, dep := range before.Dependencies {
				for i := range dep.Packages {
					dep.Packages[i].Change = ""
				}
			}
			r := edit("int")
			if err := r.Compare(baseline(t, before)); err != nil || !r.NeedsNewReview() || len(r.Delta.Lost) != 1 || !strings.HasPrefix(r.Delta.Lost[0], "missing_baseline_digest ") {
				t.Fatal(r.Delta, err)
			}
			if err := r.Compare(old); err != nil || r.NeedsNewReview() || !r.NeedsReview {
				t.Fatal(r.Delta, err)
			}
			r = edit("string")
			if err := r.Compare(old); err != nil || !r.NeedsNewReview() || len(r.Delta.Added) != 1 {
				t.Fatal(r.Delta, err)
			}
		})
	}
}

func TestSameMethodPerConsumer(t *testing.T) {
	dir, host := fixture(t), t.TempDir()
	write(t, host, "go.mod", "module "+shop+"\n"+pin)
	sum, err := os.ReadFile(filepath.Join(dir, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, host, "go.sum", string(sum))
	write(t, dir, "contract/rpc/service.go", strings.Replace(rpc, "Get", "Fetch", 1))
	r := inspect(t, host, dir)
	if err := r.Compare(baseline(t, inspect(t, dir))); err != nil || len(r.Delta.Existing) != 3 || len(r.Delta.Added) != 3 || !slices.IsSorted(r.Delta.Added) {
		t.Fatal(r.Delta, err)
	}
	for _, k := range r.Delta.Added {
		if !strings.HasPrefix(k, "edge "+shop+" ") {
			t.Fatal(k)
		}
	}
}
