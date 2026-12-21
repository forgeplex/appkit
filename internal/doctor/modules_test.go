package doctor

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
)

const sampleKit = "internal.invalid/private/kit"

func put(t *testing.T, root, rel, text string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

// A minimal isolated file proxy, containing only .mod and .info. Module graph
// inspection must not require a source download or package compilation.
func cached(t *testing.T, root, name, version, reqs string) {
	t.Helper()
	p := "cache/download/" + name + "/@v/" + version
	put(t, root, p+".mod", "module "+name+"\n\ngo 1.24\n"+reqs)
	put(t, root, p+".info", `{"Version":"`+version+`","Time":"2025-01-01T00:00:00Z"}`)
}

func fingerprints(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	files := make(map[string][32]byte)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[path] = sha256.Sum256(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func findSelection(t *testing.T, r ModulesReport, role, mode, dep string) Selection {
	t.Helper()
	for _, s := range r.Modules {
		if s.Module == role && s.Mode == mode && s.Dependency == dep {
			return s
		}
	}
	t.Fatalf("missing %s/%s/%s in %+v", role, mode, dep, r.Modules)
	return Selection{}
}

func inspectFixture(t *testing.T, work string) ModulesReport {
	t.Helper()
	dir := t.TempDir()
	var network atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		network.Add(1)
		http.Error(w, "unexpected request", http.StatusForbidden)
	}))
	defer server.Close()
	t.Setenv("GOPROXY", strings.Replace(server.URL, "://", "://user:secret@", 1))
	t.Setenv("GOMODCACHE", filepath.Join(dir, "offline metadata"))
	t.Setenv("GOENV", "off")
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	put(t, dir, "appkit-lint", "#!/bin/sh\ntouch "+dir+"/executed\n")
	if err := os.Chmod(filepath.Join(dir, "appkit-lint"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"v0.1.0", "v0.2.0", "v0.3.0"} {
		cached(t, os.Getenv("GOMODCACHE"), sampleKit, version, "")
	}
	cached(t, os.Getenv("GOMODCACHE"), sampleKit+"/cache/redis", "v0.2.0", "")
	cached(t, os.Getenv("GOMODCACHE"), "hidden.invalid/indirect", "v1.0.0", "require "+sampleKit+" v0.2.0\n")
	put(t, dir, "app/go.mod", "module hidden.invalid/app\ngo 1.24\nrequire (\n"+sampleKit+" v0.1.0\nhidden.invalid/indirect v1.0.0\n"+sampleKit+"/cache/redis v0.2.0\n)\n")
	put(t, dir, "app/go.sum", "")
	put(t, dir, "app/contract/go.mod", "module hidden.invalid/app/contract\ngo 1.24\nrequire "+sampleKit+" v0.1.0 // indirect\n")
	put(t, dir, "app/contract/go.sum", "")
	put(t, dir, "kit/go.mod", "module "+sampleKit+"\ngo 1.24\n")
	put(t, dir, "go.work", "go 1.24\nuse (\n./app\n./app/contract\n)\n"+work)
	put(t, dir, "go.work.sum", "")
	before := fingerprints(t, dir)
	read := func() ModulesReport {
		return CheckModules(filepath.Join(dir, "app"), sampleKit, "v0.4.0")
	}
	r := read()
	if !reflect.DeepEqual(r, read()) || !reflect.DeepEqual(before, fingerprints(t, dir)) || network.Load() != 0 {
		t.Fatal("unstable report, project/cache mutation, unexpected tool execution or network access")
	}
	var out bytes.Buffer
	if err := r.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(&out).Encode(r); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{dir, "internal.invalid", "hidden.invalid", "secret", "127.0.0.1"} {
		if strings.Contains(out.String(), secret) {
			t.Fatalf("unredacted report: %s", out.String())
		}
	}
	return r
}

func TestOfflineModuleSources(t *testing.T) {
	r := inspectFixture(t, "use ./kit\n")
	root := findSelection(t, r, "root", "standalone", "appkit")
	if root.Declared != "v0.1.0" || root.Selected != "v0.2.0" || root.Status != "different" || !strings.Contains(root.Detail, "MVS") {
		t.Fatalf("MVS: %+v", root)
	}
	contract := findSelection(t, r, "contract", "standalone", "appkit")
	if !contract.Indirect || contract.Selected != "v0.1.0" || contract.Status != "ok" {
		t.Fatalf("independent contract: %+v", contract)
	}
	for _, role := range []string{"root", "contract"} {
		if s := findSelection(t, r, role, "workspace", "appkit"); s.Source != "workspace" || s.Status != "different" || s.Selected != "" {
			t.Fatalf("workspace source: %+v", s)
		}
	}
	if len(r.Modules) != 6 || findSelection(t, r, "root", "standalone", "cache/redis").Status != "ok" {
		t.Fatalf("unused optional modules: %+v", r.Modules)
	}
	if len(r.Tools) != 2 || r.Tools[0].Version != "v0.4.0" || r.Tools[1].Status != "unknown" {
		t.Fatalf("tools: %+v", r.Tools)
	}
}

func TestWorkspaceOverrides(t *testing.T) {
	for _, tc := range []struct{ spec, source, version string }{
		{"./kit", "local-replace", ""},
		{sampleKit + " v0.3.0", "version-replace", "v0.3.0"},
	} {
		r := inspectFixture(t, "replace "+sampleKit+" => "+tc.spec+"\n")
		s := findSelection(t, r, "root", "workspace", "appkit")
		if s.Source != tc.source || s.Selected != "v0.2.0" || s.Replacement != tc.version || !strings.Contains(s.Detail, "go.work") {
			t.Fatalf("go.work replace: %+v", s)
		}
	}
}

func TestLocalModuleAndUnknownEvidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOMODCACHE", filepath.Join(dir, "empty"))
	t.Setenv("GOWORK", "off")
	t.Setenv("GOENV", "off")
	const mod = "module custom.invalid/work\ngo 1.24\nrequire " + sampleKit + " v0.1.0\n"
	put(t, dir, "kit/go.mod", "module "+sampleKit+"\ngo 1.24\n")
	put(t, dir, "app/go.mod", mod+"replace "+sampleKit+" => ../kit\n")
	read := func() Selection {
		r := CheckModules(filepath.Join(dir, "app"), sampleKit, "(devel)")
		if len(r.Modules) != 1 || r.Tools[0].Status != "unknown" {
			t.Fatalf("unexpected rows %+v", r)
		}
		return r.Modules[0]
	}
	if s := read(); s.Source != "local-replace" || !strings.Contains(s.Detail, "go.mod") {
		t.Fatalf("relative replace: %+v", s)
	}
	for _, tc := range []struct{ data, want string }{
		{mod, "缓存"},
		{"invalid private.invalid/secret\n", "go.mod"},
	} {
		put(t, dir, "app/go.mod", tc.data)
		if s := read(); s.Status != "unknown" || !strings.Contains(s.Detail, tc.want) || s.Fix == "" || s.Selected != "" || strings.Contains(s.Detail, "private.invalid") {
			t.Fatalf("missing evidence: %+v", s)
		}
	}
}

func TestRecognizeLintBuildInfo(t *testing.T) {
	info := &debug.BuildInfo{Path: sampleKit + "/lint/cmd/appkit-lint", Main: debug.Module{Path: sampleKit + "/lint", Version: "v0.8.1"}}
	if actual := lintVersion(sampleKit, info); actual != "v0.8.1" {
		t.Fatalf("lint module version: %q", actual)
	}
	info.Main.Replace = &debug.Module{Path: "private.invalid/other"}
	if actual := lintVersion(sampleKit, info); actual != "" {
		t.Fatalf("replacement mistaken for published lint: %q", actual)
	}
	info.Main.Replace = nil
	info.Path = "private.invalid/other"
	if actual := lintVersion(sampleKit, info); actual != "" {
		t.Fatalf("unrelated executable mistaken for lint: %q", actual)
	}
}

func TestWorkspaceMembership(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
	t.Setenv("GOMODCACHE", filepath.Join(dir, "offline"))
	t.Setenv("GOENV", "off")
	put(t, dir, "go.work", "go 1.24\nuse ./app\n")
	put(t, dir, "app/go.mod", "module custom.invalid/app\ngo 1.24\n")
	put(t, dir, "app/contract/go.mod", "module custom.invalid/app/contract\ngo 1.24\n")
	r := CheckModules(filepath.Join(dir, "app"), sampleKit, "v0.3.0")
	if s := findSelection(t, r, "contract", "workspace", "appkit"); s.Status != "unknown" || !strings.Contains(s.Fix, "go work edit") {
		t.Fatalf("contract omitted from workspace: %+v", s)
	}
	if s := findSelection(t, r, "contract", "standalone", "appkit"); s.Source != "absent" || !strings.Contains(s.Fix, "-module") {
		t.Fatalf("standalone: %+v", s)
	}
}

func TestToolAndSubmoduleComparison(t *testing.T) {
	const framework = "github.com/forgeplex/appkit"
	dir := t.TempDir()
	t.Setenv("GOMODCACHE", filepath.Join(dir, "cache"))
	t.Setenv("GOWORK", "off")
	t.Setenv("GOENV", "off")
	cached(t, os.Getenv("GOMODCACHE"), framework, "v0.5.0", "")
	cached(t, os.Getenv("GOMODCACHE"), framework+"/cache/redis", "v0.4.0", "")
	const base = "module custom.invalid/work\ngo 1.24\nrequire " + framework + " v0.5.0\nrequire " + framework + "/cache/redis v0.4.0\n"
	put(t, dir, "go.mod", base)
	r := CheckModules(dir, framework, "v0.3.0")
	if r.Tools[0].Status != "different" || !strings.Contains(r.Tools[0].Detail, "v0.5.0") {
		t.Fatalf("CLI skew: %+v", r.Tools[0])
	}
	if s := findSelection(t, r, "root", "standalone", "cache/redis"); s.Status != "different" || !strings.Contains(s.Detail, "v0.5.0") {
		t.Fatalf("Redis skew: %+v", s)
	}
	r.Tools = []Tool{tool("appkit-lint", "v0.4.0", "PATH", "lint")}
	r.compareTools(framework, "v0.5.0")
	if r.Tools[0].Status != "different" || !strings.Contains(r.Tools[0].Detail, "v0.5.0") {
		t.Fatalf("lint skew: %+v", r.Tools[0])
	}
	put(t, dir, "kit/go.mod", "module "+framework+"\ngo 1.24\n")
	put(t, dir, "go.mod", base+"replace "+framework+" => ./kit\n")
	r = CheckModules(dir, framework, "v0.3.0")
	if r.Tools[0].Status == "different" || findSelection(t, r, "root", "standalone", "cache/redis").Status == "different" {
		t.Fatalf("local source has no comparable tag: %+v", r)
	}
}

func TestMissingReplacementAndExcludedVersion(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOMODCACHE", filepath.Join(dir, "empty-cache"))
	t.Setenv("GOWORK", "off")
	t.Setenv("GOENV", "off")
	put(t, dir, "private-dir/readme", "not a module")
	const base = "module example.org/app\ngo 1.24\nrequire example.org/kit v0.1.0\n"
	for _, tc := range []struct{ directive, status, hint string }{
		{"replace example.org/kit => ../private-dir", "unknown", "replace"},
		{"replace example.org/kit => ../private-absent", "unknown", "replace"},
		{"replace example.org/kit => example.org/private-fork v0.1.0", "unknown", "GOMODCACHE"},
		{"exclude example.org/kit v0.1.0", "different", "exclude"},
	} {
		put(t, dir, "app/go.mod", base+tc.directive+"\n")
		before := fingerprints(t, dir)
		r := CheckModules(filepath.Join(dir, "app"), "example.org/kit", "(devel)")
		s := findSelection(t, r, "root", "standalone", "appkit")
		if s.Status != tc.status || s.Selected != "" || s.Declared != "v0.1.0" || !strings.Contains(s.Fix, tc.hint) ||
			strings.Contains(s.Detail+s.Fix, "private-") || strings.Contains(s.Detail+s.Fix, dir) {
			t.Fatalf("%s: %+v", tc.directive, s)
		}
		if !reflect.DeepEqual(before, fingerprints(t, dir)) {
			t.Fatal("inspection changed project files")
		}
	}
}

func TestWorkspaceAddsOrRaisesTransitiveModule(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOMODCACHE", filepath.Join(dir, "metadata"))
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
	t.Setenv("GOENV", "off")
	for _, version := range []string{"v0.1.0", "v0.2.0"} {
		cached(t, os.Getenv("GOMODCACHE"), sampleKit, version, "")
	}
	cached(t, os.Getenv("GOMODCACHE"), "hidden.invalid/helper", "v1.0.0", "require "+sampleKit+" v0.1.0\n")
	put(t, dir, "go.work", "go 1.24\nuse (\n./app\n./sibling\n)\n")
	put(t, dir, "sibling/go.mod", "module hidden.invalid/sibling\ngo 1.24\nrequire "+sampleKit+" v0.2.0\n")
	for _, tc := range []struct{ require, selected string }{
		{"", ""},
		{"require hidden.invalid/helper v1.0.0\n", "v0.1.0"},
	} {
		put(t, dir, "app/go.mod", "module custom.invalid/app\ngo 1.24\n"+tc.require)
		r := CheckModules(filepath.Join(dir, "app"), sampleKit, "(devel)")
		standalone := findSelection(t, r, "root", "standalone", "appkit")
		work := findSelection(t, r, "root", "workspace", "appkit")
		if standalone.Selected != tc.selected || work.Selected != "v0.2.0" || work.Declared != "" || work.Status != "different" || !strings.Contains(work.Detail, "工作区") {
			t.Errorf("standalone=%+v workspace=%+v", standalone, work)
		}
	}
}

func TestRequiredVersionUsesActualGraph(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOMODCACHE", cache)
	cached(t, cache, sampleKit, "v0.1.0", "")
	put(t, root, "go.mod", "module example.com/sample\n\ngo 1.24\nrequire "+sampleKit+" v0.1.0\n")
	r := CheckModules(root, sampleKit, "(devel)")
	if !r.RequireVersion("v0.1.0") || r.RequireVersion("v0.1.1") || r.Modules[0].Status != "different" {
		t.Fatal(r)
	}
	put(t, root, "contract/go.mod", "module example.com/sample/contract\n\ngo 1.24\n")
	r = CheckModules(root, sampleKit, "(devel)")
	if r.RequireVersion("v0.1.0") {
		t.Fatal("absent contract selection accepted")
	}
}
