package acceptance

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/contracttest"
)

// pinSampleContract shares a release-shaped archive across independent projects.
// Only the existing module download cache and the synthetic file proxy are read.
// Never install the synthetic contract in the developer's default Go cache.
func (w *workspace) pinSampleContract(t *testing.T, dirs ...string) string {
	t.Helper()
	src := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(w.contracts, "sample"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			name := filepath.Join("sample", entry.Name())
			src[filepath.ToSlash(name)] = string(read(t, filepath.Join(w.contracts, name)))
		}
	}
	cache := contracttest.New(t)
	var proxy string
	for _, dir := range dirs {
		w.goOK(t, dir, nil, "mod", "edit", "-require=example.test/contracts@v0.1.0")
		proxy = cache.Pin(t, dir, "example.test/contracts", "v0.1.0", src)
	}
	local := strings.TrimSpace(string(w.goOK(t, w.root, nil, "env", "GOMODCACHE")))
	t.Setenv("GOMODCACHE", t.TempDir())
	return proxy + "," + (&url.URL{Scheme: "file", Path: filepath.Join(local, "cache", "download")}).String()
}

// A single contract version is pinned for the provider, the independently
// generated catalog consumer, and a second consumer in the composition root.
func TestManagedConsumerMethods(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	w := newWorkspace(t)
	w.generateContract(t, contractShape{})
	bravo := w.project(t, "bravo", false, false)
	catalog := w.project(t, "catalog", false, false)
	shop := w.project(t, "shop", true, false)
	w.link(t, shop, "bravo", bravo)
	w.link(t, shop, "catalog", catalog)
	proxy := w.pinSampleContract(t, bravo, catalog, shop)
	const use = `  - path: example.test/contracts/sample
`
	const needs = `    consumes:
      - {type: Service, field: Primary}
      - {type: Service, field: Health, name: east}
      - {type: Service, field: Standby, name: backup, optional: true}
`
	setup := func(dir, spec string) {
		t.Helper()
		declare(t, dir, func(data string) string {
			data = strings.Replace(data, `contracts: ""`, "contracts: example.test/contracts", 1)
			data = strings.Replace(data, "modules: []", "modules: [{path: example.test/bravo}, {path: example.test/catalog}]", 1)
			return strings.Replace(data, "packages: []", "packages:\n"+use+spec, 1)
		})
		w.goOK(t, dir, []string{"GOPROXY=" + proxy, "GOFLAGS=-modcacherw"}, "mod", "tidy")
	}
	write(t, filepath.Join(bravo, "internal/bravo/echo.go"), render(t, "selected_provider.go.tmpl", nil))
	write(t, filepath.Join(bravo, assembly.APIFile), []byte(`version: 1
operations: []
errors:
  - {code: BRAVO_NOT_FOUND, status: 404, message: not found}
  - {code: FIXTURE_REJECTED, status: 409, message: rejected}
`))
	write(t, filepath.Join(bravo, "contract_test.go"), render(t, "managed_conform_test.go.tmpl", nil))
	setup(bravo, "    provides: [{type: Service}, {type: Service, name: east}]\n")
	w.validate(t, bravo)
	write(t, filepath.Join(shop, "cmd/shop/bindings_test.go"), render(t, "selected_host_test.go.tmpl", nil))
	baseline := map[string]string{}
	for _, dir := range []string{catalog, shop} {
		name := "catalog"
		if dir == shop {
			name = "shop"
		}
		write(t, filepath.Join(dir, assembly.APIFile), []byte(strings.ReplaceAll(readItem, "catalog", name)))
		write(t, filepath.Join(dir, "internal", name, "usecase_getitem.go"), render(t, "selected_query.go.tmpl", name))
		write(t, filepath.Join(dir, "internal", name, "usecase_getitem_test.go"), render(t, "selected_query_test.go.tmpl", name))
		setup(dir, needs)
		w.validate(t, dir)
		for _, path := range []string{"internal/module/module.go", "internal/" + name + "/service.go"} {
			file := filepath.Join(dir, path)
			baseline[file] = string(read(t, file))
		}
	}
	limited := strings.NewReplacer("field: Primary", "field: Primary, methods: [Echo]", "field: Health", "field: Health, methods: [Ping]", "field: Standby", "field: Standby, methods: [Echo]").Replace(needs)
	t.Setenv("FIXTURE_SELECTED", "yes")
	// The same wrapped calls must preserve error codes and statuses while
	// the provider enforces the catalog and consumers select their methods.
	const strict = "\nerrorCodes: strict\n"
	declare(t, bravo, func(s string) string { return s + strict })
	w.validate(t, bravo)
	for _, dir := range []string{catalog, shop} {
		declare(t, dir, func(s string) string { return strings.Replace(s, needs, limited, 1) })
		if err := assembly.Generate(t.Context(), dir, true); err != nil {
			t.Fatal(err)
		}
		w.validate(t, dir)
	}
	// The same source file must switch from a specific compiler error back to
	// a buildable call after the policy is withdrawn.
	bad := filepath.Join(catalog, "internal/catalog/unselected.go")
	write(t, bad, []byte("package catalog\nfunc useExtra(d Dependencies) { _ = d.Primary.Ping }\n"))
	out, err := w.goCommand(t, catalog, nil, "build", "-mod=readonly", "./...")
	if err == nil || !strings.Contains(string(out), "d.Primary.Ping undefined") {
		t.Fatalf("expected an unavailable method, got %v %s", err, out)
	}
	t.Setenv("FIXTURE_SELECTED", "")
	declare(t, bravo, func(s string) string { return strings.TrimSuffix(s, strict) })
	w.validate(t, bravo)
	for _, dir := range []string{catalog, shop} {
		declare(t, dir, func(s string) string { return strings.Replace(s, limited, needs, 1) })
		w.validate(t, dir)
	}
	for path, data := range baseline {
		if string(read(t, path)) != data {
			t.Fatalf("residual generated changes in %s", path)
		}
	}
}
