package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/contracttest"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/scaffold"
	"github.com/forgeplex/appkit/ruleset"
)

func TestCheckModuleRoles(t *testing.T) {
	const (
		host   = "github.com/forgeplex/shop"
		domain = "github.com/forgeplex/catalog"
		mods   = "module " + host + "\ngo 1.27.4\nrequire " + domain + " v1.0.0\nrequire " + manifest.Framework + " v0.26.12\n"
		roles  = "version: 1\nproject: " + host + "\nmodules:\n  - {path: " + host + ", kind: system}\n  - {path: " + domain + ", kind: domain, scope: product, versions: [v1.0.0]}\n"
	)
	dir, catalog := t.TempDir(), filepath.Join(t.TempDir(), "roles.yml")
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(dir, ".appkit.yml"), "version: 2\nkind: system\nsystem: shop\nmodule: "+host+"\nmodules: [{path: "+domain+"}]\n")
	put(filepath.Join(dir, "go.mod"), mods)
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	cache := contracttest.New(t)
	cache.Pin(t, dir, manifest.Framework, "v0.26.12", map[string]string{})
	cache.Pin(t, dir, domain, "v1.0.0", map[string]string{".appkit.yml": "version: 2\nkind: domain\ndomain: catalog\nmodule: " + domain + "\n"})
	t.Setenv("GOWORK", filepath.Join(t.TempDir(), "does-not-exist"))
	check := func(want string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		err := checkProject(append([]string{"-dir", dir, "-json"}, args...), &out)
		var ds []diagnostic
		if e := json.Unmarshal(out.Bytes(), &ds); e != nil {
			t.Fatal(e, out.String())
		}
		if want == "" {
			if err != nil || len(ds) != 0 {
				t.Fatalf("unexpected %v: %s", err, out.String())
			}
			return
		}
		if err == nil || len(ds) != 1 || ds[0].Rule.ID != archcheck.ModuleBoundary || ds[0].Severity != "error" || !strings.Contains(ds[0].Reason, want) {
			t.Fatalf("want %q, got %v: %s", want, err, out.String())
		}
	}
	check("")
	check("roles.yml", "-module-roles", catalog)
	put(catalog, roles)
	check("", "-module-roles", catalog)
	put(catalog, strings.Replace(roles, "v1.0.0", "v0.9.0", 1))
	check("未覆盖选中版本", "-module-roles", catalog)
	put(catalog, strings.Replace(roles, "kind: domain, scope: product", "kind: library", 1))
	check("kind=domain", "-module-roles", catalog)
	if raw, err := os.ReadFile(filepath.Join(dir, "go.mod")); err != nil || string(raw) != mods {
		t.Fatal("modified go.mod", err)
	}
}

func TestCheckDomainModuleRoles(t *testing.T) {
	const root = "github.com/forgeplex/domain-sample"
	const system = "github.com/forgeplex/backoffice"
	dir := t.TempDir()
	if err := scaffold.Domain(scaffold.Options{Name: "sample", Module: root, Dir: dir, AppkitVersion: Version(), NoDatabase: true}, nil); err != nil {
		t.Fatal(err)
	}
	cache := contracttest.New(t)
	cache.Pin(t, dir, manifest.Framework, "v0.26.12", map[string]string{})
	cache.Pin(t, dir, system, "v1.0.0", map[string]string{".appkit.yml": "version: 2\nkind: system\nsystem: backoffice\nmodule: " + system + "\n"})
	const sdk = system + "/sdk"
	cache.Pin(t, dir, sdk, "v1.0.0", map[string]string{"client.go": "package client\n"})
	roles := filepath.Join(t.TempDir(), "roles.yml")
	write := func(file, data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(roles, "version: 1\nproject: "+root+"\nmodules:\n  - {path: "+root+", kind: domain, scope: product}\n  - {path: "+system+", kind: system, versions: [v1.0.0]}\n  - {path: "+sdk+", kind: library, versions: [v1.0.0]}\n")
	write(filepath.Join(dir, "contract/go.mod"), "module "+root+"/contract\ngo 1.27.4\nrequire "+manifest.Framework+" v0.26.12\n")
	prepare := func(dep, allowance string) {
		t.Helper()
		write(filepath.Join(dir, ".appkit.yml"), "version: 2\nkind: domain\ndomain: sample\nmodule: "+root+"\n"+allowance+": ["+dep+"]\n")
		write(filepath.Join(dir, "go.mod"), "module "+root+"\ngo 1.27.4\nrequire "+dep+" v1.0.0\nrequire "+manifest.Framework+" v0.26.12\n")
		if _, err := ruleset.Sync(dir, Version()); err != nil {
			t.Fatal(err)
		}
		if err := assembly.Generate(t.Context(), dir, false); err != nil {
			t.Fatal(err)
		}
	}
	prepare(system, "allowRequires")
	var out bytes.Buffer
	if err := checkProject([]string{"-dir", dir}, &out); err != nil {
		t.Fatalf("ordinary: %v %s", err, out.String())
	}
	out.Reset()
	if err := checkProject([]string{"-dir", dir, "-module-roles", roles}, &out); err == nil || strings.Count(out.String(), " error]") != 1 || !strings.Contains(out.String(), "[AK022 error] "+root+" -> "+system+"@v1.0.0") {
		t.Fatalf("strict: %v %s", err, out.String())
	}

	// The same host's independent SDK is a valid dependency of this domain.
	write(filepath.Join(dir, "internal/sample/client_test.go"), "package sample\nimport _ \""+sdk+"\"\n")
	prepare(sdk, "libraries")
	out.Reset()
	if err := checkProject([]string{"-dir", dir, "-module-roles", roles}, &out); err != nil {
		t.Fatalf("independent SDK: %v %s", err, out.String())
	}

	// Subject-only rows enable AK023 without selecting the host module.
	write(filepath.Join(dir, "internal/sample/decision.go"), `package sample
import "github.com/forgeplex/appkit/callctx"
func allowed(meta callctx.Meta) bool { return meta.Caller == "operator" }
`)
	out.Reset()
	if err := checkProject([]string{"-dir", dir}, &out); err != nil {
		t.Fatalf("ordinary check: %v %s", err, out.String())
	}
	write(roles, "version: 1\nproject: "+root+"\nmodules:\n  - {path: "+root+", kind: domain, scope: shared}\n  - {path: "+system+", kind: system, subjects: [operator]}\n  - {path: "+sdk+", kind: library, versions: [v1.0.0]}\n")
	out.Reset()
	err := checkProject([]string{"-dir", dir, "-module-roles", roles, "-json"}, &out)
	var ds []diagnostic
	if err == nil || json.Unmarshal(out.Bytes(), &ds) != nil {
		t.Fatalf("host identity: %v %s", err, out.String())
	}
	ds = slices.DeleteFunc(ds, func(d diagnostic) bool { return d.Severity == "advice" })
	if len(ds) != 1 || ds[0].Rule.ID != archcheck.HostIdentity ||
		ds[0].Severity != "error" || !strings.Contains(ds[0].Reason, system) || !strings.Contains(ds[0].Reason, "operator") {
		t.Fatalf("host identity: %v %s", err, out.String())
	}
}
