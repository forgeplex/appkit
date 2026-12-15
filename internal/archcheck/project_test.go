package archcheck_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/ruleset"
)

const v2base = "version: 2\nkind: domain\ndomain: alpha\nmodule: github.com/forgeplex/domain-alpha\ncontracts: github.com/forgeplex/sample-contracts/go\n"
const v2module = "module github.com/forgeplex/domain-alpha\n\ngo 1.27.4\n"
const packages = "packages:\n  - path: github.com/forgeplex/sample-contracts/go/catalogv1\n  - path: github.com/forgeplex/domain-bravo/contract/catalogv1\n"

func TestExactContractBoundaries(t *testing.T) {
	for _, base := range []string{"github.com/forgeplex/sample-contracts/go", "github.com/forgeplex/domain-bravo/contract"} {
		for _, file := range []string{"internal/alpha/use.go", "internal/alpha/use_test.go", "contract/messages/use.go", "contract/messages/use_test.go"} {
			name := "alpha"
			if strings.HasSuffix(file, "_test.go") {
				name += "_test"
			}
			for _, x := range []struct {
				path, alias string
				ok          bool
			}{
				{base + "/catalogv1", "example", true}, {base + "/stockv1", ".", false},
				{base + "/catalogv1/sub", "_", false}, {base + "/catalogv10", "alias", false},
				{"github.com/forgeplex/domain-bravo", "", false},
				{"github.com/forgeplex/tools/testkit", "fake", true}, {"github.com/forgeplex/tools/private", "_", false},
				{"github.com/forgeplex/domain-alpha/internal/alpha/fake", "local", !strings.HasPrefix(file, "contract/")},
			} {
				files := map[string]string{
					".appkit.yml":     v2base + packages + "allowRequires: [github.com/forgeplex/tools]\nlibraries: [github.com/forgeplex/tools/testkit]\n",
					"go.mod":          v2module + "require " + base + " v0.1.0\n",
					"contract/go.mod": "module github.com/forgeplex/domain-alpha/contract\ngo 1.27.4\nrequire " + base + " v0.1.0\n",
					file:              fmt.Sprintf("package %s\nimport %s %q\n", name, x.alias, x.path),
				}
				dir := writeRepo(t, files)
				cfg, err := archcheck.LoadConfig(dir)
				if err != nil {
					t.Fatal(err)
				}
				vs, err := archcheck.CheckImports(dir, cfg)
				if err != nil {
					t.Fatal(err)
				}
				if (len(vs) == 0) != x.ok || len(vs) > 1 || !x.ok && (vs[0].Line != 2 || vs[0].File != file || !strings.Contains(vs[0].Msg, x.path)) {
					t.Fatalf("%s %s / expected ok=%v, got %v", file, x.path, x.ok, vs)
				}
				if v, err := archcheck.CheckRequires(dir, cfg); err != nil || len(v) != 0 {
					t.Fatal(v, err)
				}
			}
		}
	}
}
func TestV2DeclarationParity(t *testing.T) {
	for _, extra := range []string{
		"unknown: true", "tenant: true", "---\nversion: 1", "domain: alpha",
		"allowRequires: [github.com/forgeplex/domain-bravo]", "allowRequires: [github.com/forgeplex/domain-bravo/contract]",
		"libraries: [github.com/forgeplex/sample-contracts/go/stockv1]",
		packages + "  - path: github.com/forgeplex/domain-bravo/contract/catalogv1",
		packages + "    consumes: [{type: Service, field: Catalog, optional: true}, {type: Service, field: Other}]",
		packages + "    consumes: [{type: Service, field: Catalog}]\n    provides: [{type: Service}]",
		packages + "    provides: [{type: Service, optional: true}]",
		packages + "    consumes: [{type: Service, name: Bad, field: Catalog}]",
	} {
		data := v2base + extra + "\n"
		dir := writeRepo(t, map[string]string{".appkit.yml": data, "go.mod": v2module})
		_, e1 := archcheck.LoadConfig(dir)
		_, e2 := ruleset.LoadAppConfig(dir)
		if e1 == nil || e2 == nil {
			t.Fatalf("accepted invalid declaration %q: %v %v", extra, e1, e2)
		}
	}
	data := v2base + packages + "    consumes: [{type: Service, field: Catalog, name: blue, optional: true}]\n"
	dir := writeRepo(t, map[string]string{".appkit.yml": data, "contract/go.mod": "module github.com/forgeplex/domain-alpha/contract\n", "go.mod": v2module + "require github.com/forgeplex/domain-bravo v1.0.0\n"})
	cfg, err := archcheck.LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Project.Packages[0].Consumes) != 0 || !cfg.Project.Packages[1].Consumes[0].Optional {
		t.Fatal("type-only or optional misinterpreted")
	}
	if vs, err := archcheck.CheckRequires(dir, cfg); err != nil || len(vs) != 1 || !strings.Contains(vs[0].Msg, "domain-bravo") {
		t.Fatal(vs, err)
	}
}

func TestV2ModuleReplacementBoundaries(t *testing.T) {
	for _, repo := range []string{"go.mod", "contract/go.mod"} {
		for _, tc := range []struct {
			old, new string
			ok       bool
		}{
			{"example.org/util", "github.com/forgeplex/domain-bravo v0.1.0", false},
			{"github.com/forgeplex/sample-contracts/go", "example.org/unrelated v0.1.0", false},
			{"github.com/forgeplex/sample-contracts/go", "github.com/forgeplex/sample-contracts/go v0.2.0", true},
			{"github.com/forgeplex/appkit", "../appkit", true},
		} {
			files := map[string]string{".appkit.yml": v2base + packages, "go.mod": v2module, "contract/go.mod": "module github.com/forgeplex/domain-alpha/contract\n\ngo 1.27.4\n"}
			files[repo] += "replace " + tc.old + " => " + tc.new + "\n"
			dir := writeRepo(t, files)
			cfg, err := archcheck.LoadConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			vs, err := archcheck.CheckRequires(dir, cfg)
			if err != nil || (len(vs) == 0) != tc.ok || len(vs) > 0 && (vs[0].File != repo || vs[0].Line != 4 || !strings.Contains(vs[0].Msg, "replace")) {
				t.Fatalf("%s %+v: %v %v", repo, tc, vs, err)
			}
		}
	}
}

func TestV2SystemIndirectContractGrantsNoImports(t *testing.T) {
	const project = "version: 2\nkind: system\nsystem: shop\nmodule: github.com/forgeplex/shop\nmodules: [{path: github.com/forgeplex/catalog}]\n"
	const peer = "github.com/forgeplex/catalog/contract"
	for _, c := range []struct {
		path, mark string
		allowed    bool
	}{
		{peer, " // indirect", true},
		{peer, "", false},
		{"github.com/forgeplex/domain-other", " // indirect", false},
		{peer + "/labels", " // indirect", false},
	} {
		dir := writeRepo(t, map[string]string{
			".appkit.yml":            project,
			"go.mod":                 "module github.com/forgeplex/shop\n\ngo 1.27.4\nrequire " + c.path + " v0.1.0" + c.mark + "\n",
			"cmd/shop/entry_test.go": "package main_test\nimport _ \"" + peer + "/labels\"\n",
		})
		cfg, err := archcheck.LoadConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		if vs, err := archcheck.CheckRequires(dir, cfg); err != nil || (len(vs) == 0) != c.allowed {
			t.Errorf("module %+v: %v %v", c, vs, err)
		}
		if vs, err := archcheck.CheckImports(dir, cfg); err != nil || len(vs) != 1 || vs[0].File != "cmd/shop/entry_test.go" || vs[0].Line != 2 {
			t.Errorf("import %+v: %v %v", c, vs, err)
		}
	}
}

func TestV2ContractCannotImportItsImplementation(t *testing.T) {
	const root = "github.com/forgeplex/domain-alpha"
	for _, file := range []string{"contract/api.go", "contract/api_test.go"} {
		for _, imp := range []string{root, root + "/internal/alpha", root + "/contractor"} {
			dir := writeRepo(t, map[string]string{
				".appkit.yml":     v2base + packages,
				"go.mod":          v2module,
				"contract/go.mod": "module " + root + "/contract\n\ngo 1.27.4\n",
				assembly.APIFile:  "version: 1\noperations: []\n",
				file: fmt.Sprintf(`package contract
import (
	_ %q
	_ %q
	_ "github.com/forgeplex/domain-bravo/contract/catalogv1"
)
`, imp, root+"/contract/messages"),
			})
			if err := assembly.Generate(t.Context(), dir, false); err != nil {
				t.Fatal(err)
			}
			vs, err := archcheck.Run(dir)
			if err != nil || len(vs) != 1 || vs[0].Line != 3 || vs[0].File != file ||
				!strings.Contains(vs[0].Msg, "禁止反向 import 根域模块 "+imp) {
				t.Fatalf("%s import %q: %v, %v", file, imp, vs, err)
			}
		}
	}
}

func TestManagedPrefixParity(t *testing.T) {
	for _, org := range []string{"github.com/forgeplex", "github.com/exampleorg", "git.example.org/org"} {
		t.Run(org, func(t *testing.T) {
			root := org + "/product-sample"
			peer := org + "/domain-orders"
			decl := "version: 2\nkind: domain\ndomain: sample\nmodule: " + root + "\n"
			for _, c := range []struct {
				path, require                string
				declare, okImport, okRequire bool
			}{
				{peer, peer, false, false, false},
				{peer + "/contract/line", peer + "/contract", false, false, false},
				{peer + "/contract/line", peer + "/contract", true, true, true},
				{peer + "/contract/lines", peer + "/contract", true, false, true},
				{peer + "/contract/line/sub", peer + "/contract", true, false, true},
				{peer, peer, true, false, false},
				{org + "/domain-items/contract/line", org + "/domain-items/contract", true, false, false},
				{org + "-tools/domain-orders", org + "-tools/domain-orders", false, true, true},
				{"github.com/forgeplex/domain-other", "github.com/forgeplex/domain-other", false, false, false},
				{"github.com/google/uuid", "github.com/google/uuid", false, true, true},
				{"strings", "github.com/google/uuid", false, true, true},
				{"github.com/forgeplex/appkit/apperr", "github.com/forgeplex/appkit", false, true, true},
			} {
				files := map[string]string{".appkit.yml": decl, "go.mod": "module " + root + "\nrequire " + c.require + " v0.1.0\n", "contract/go.mod": "module " + root + "/contract\nrequire " + c.require + " v0.1.0\n"}
				if c.declare {
					files[".appkit.yml"] += "packages:\n  - path: " + peer + "/contract/line\n"
				}
				for _, file := range []string{"internal/sample/lib.go", "internal/sample/lib_test.go", "contract/api/lib.go", "contract/api/lib_test.go"} {
					files[file] = "package api\nimport _ " + fmt.Sprintf("%q", c.path) + "\n"
				}
				dir := writeRepo(t, files)
				cfg, err := archcheck.LoadConfig(dir)
				if err != nil {
					t.Fatal(err)
				}
				count := 4
				if c.okImport {
					count = 0
				}
				if c.path == org+"-tools/domain-orders" {
					// A neighboring namespace is not a managed project. Production
					// imports still require the SDK boundary. Both test imports stay legal.
					if cfg.Project.Managed(c.path) {
						t.Fatalf("incorrect managed prefix: %s", c.path)
					}
					count = 2
				}
				if vs, err := archcheck.CheckImports(dir, cfg); err != nil || len(vs) != count {
					t.Fatalf("%+v imports: %v %v", c, vs, err)
				}
				count = 2
				if c.okRequire {
					count = 0
				}
				if vs, err := archcheck.CheckRequires(dir, cfg); err != nil || len(vs) != count {
					t.Fatalf("%+v requirements: %v %v", c, vs, err)
				}
			}
			for _, field := range []string{"libraries", "allowRequires"} {
				dir := writeRepo(t, map[string]string{".appkit.yml": decl + field + ": [" + peer + "]\n", "go.mod": "module " + root + "\n"})
				if _, err := archcheck.LoadConfig(dir); err == nil {
					t.Errorf("%s waived implementation %s", field, peer)
				}
			}
			files := map[string]string{".appkit.yml": decl, "contract/go.mod": "module " + root + "/contract\n", "go.mod": "module " + root + "\nreplace example.com/foo v0.1.0 => " + peer + " v0.2.0\n"}
			d := writeRepo(t, files)
			cfg, err := archcheck.LoadConfig(d)
			if err != nil {
				t.Fatal(err)
			}
			if vs, err := archcheck.CheckRequires(d, cfg); err != nil || len(vs) != 1 {
				t.Fatalf("module replacement: %v %v", vs, err)
			}
		})
	}
}

func TestNonTenantLayoutValidationAndAdvice(t *testing.T) {
	pgBase := v2base + "postgres: true\ntenant: false\n"
	for _, extra := range []string{
		"tenantBatch: true\n",
		"sharedRows: [records]\n",
		"tenantChildren:\n  - {table: details, column: record_id, parent: records}\n",
	} {
		dir := writeRepo(t, map[string]string{
			".appkit.yml": pgBase + extra,
			"go.mod":      v2module,
		})
		if _, err := archcheck.LoadConfig(dir); err == nil {
			t.Fatalf("expected non-tenant declaration to reject %q", extra)
		}
	}

	// Backward compatibility: tenant: false + sharedTables remains accepted,
	// and RunWithAdvice emits non-blocking [shared-tables] advice.
	dir := writeRepo(t, map[string]string{
		".appkit.yml":     pgBase + "sharedTables: [records]\n",
		"go.mod":          v2module,
		"contract/go.mod": "module github.com/forgeplex/domain-alpha/contract\n\ngo 1.27.4\n",
		assembly.APIFile:  "version: 1\noperations: []\n",
	})
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	cfg, err := archcheck.LoadConfig(dir)
	if err != nil {
		t.Fatalf("expected sharedTables compatibility on non-tenant domain: %v", err)
	}
	vs, advice, err := archcheck.RunWithAdvice(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("unexpected blocking violations: %v", vs)
	}
	found := false
	for _, a := range advice {
		if a.File == ".appkit.yml" && strings.Contains(a.Msg, "[shared-tables]") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected [shared-tables] advice, got %v", advice)
	}
}

func TestTechnicalDependencyOwnership(t *testing.T) {
	for _, tc := range []struct {
		file, imp string
		allowed   bool
	}{
		{"internal/alpha/process.go", "example.net/payment/sdk", false},
		{"internal/alpha/process.go", "database/sql", false},
		{"internal/alpha/process.go", "net/url", true},
		{"internal/alpha/process.go", "net/mail", true},
		{"internal/alpha/process.go", "net/mail/extra", false},
		{"internal/alpha/process.go", "net/smtp", false},
		{"internal/alpha/process.go", "net/http", false},
		{"internal/alpha/process.go", "net", false},
		{"internal/alpha/process.go", "github.com/forgeplex/appkit/pgtx", false},
		{"internal/alpha/process.go", "github.com/forgeplex/appkit/apperr", true},
		{"internal/alpha/process.go", "github.com/forgeplex/domain-bravo/contract/catalogv1", true},
		{"internal/postgres/store.go", "github.com/jackc/pgx/v5", true},
		{"internal/postgres/store.go", "example.net/payment/sdk", true},
		{"internal/postgres/store.go", "example.net/payment/sdk/extra", false},
		{"internal/postgres/store.go", "example.net/other", false},
	} {
		dir := writeRepo(t, map[string]string{".appkit.yml": v2base + "libraries: [example.net/payment/sdk]\n" + packages, "go.mod": v2module, tc.file: fmt.Sprintf("package alpha\nimport impl %q\n", tc.imp)})
		cfg, err := archcheck.LoadConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		vs, err := archcheck.CheckImports(dir, cfg)
		if err != nil || (len(vs) == 0) != tc.allowed {
			t.Errorf("%s %s: %v %v", tc.file, tc.imp, vs, err)
		}
	}
}

func TestSystemExternalPackageNeedsExactDeclaration(t *testing.T) {
	for _, suffix := range []string{"", "/extra"} {
		repo := writeRepo(t, map[string]string{
			".appkit.yml":                 "version: 2\nkind: system\nsystem: shop\nmodule: example.org/shop\nlibraries: [example.net/delivery]\n",
			"go.mod":                      "module example.org/shop\ngo 1.27.4\n",
			"internal/module/provider.go": "package module\nimport _ \"example.net/delivery" + suffix + "\"\n",
		})
		cfg, err := archcheck.LoadConfig(repo)
		if err != nil {
			t.Fatal(err)
		}
		vs, err := archcheck.CheckImports(repo, cfg)
		if err != nil || (len(vs) == 0) != (suffix == "") {
			t.Fatalf("suffix %q: %v %v", suffix, vs, err)
		}
	}
}

func TestDomainRequiresIndependentContract(t *testing.T) {
	for _, tc := range []struct {
		name, manifest, root, nested string
		reject                       bool
	}{
		{"missing", v2base, v2module, "", true},
		{"empty", v2base, v2module, "\n", true},
		{"wrong owner", v2base, v2module, "module github.com/forgeplex/domain-bravo/contract\n", true},
		{"catalog only", v2base, v2module, "module github.com/forgeplex/domain-alpha/contract\n", false},
		{"system", "version: 2\nkind: system\nsystem: shop\nmodule: example.org/shop\n", "module example.org/shop\n", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{".appkit.yml": tc.manifest, "go.mod": tc.root}
			if tc.nested != "" {
				files["contract/go.mod"] = tc.nested
			}
			dir := writeRepo(t, files)
			cfg, err := archcheck.LoadConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			violations, err := archcheck.CheckRequires(dir, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if tc.reject {
				if len(violations) != 1 || violations[0].File != "contract/go.mod" || !strings.Contains(violations[0].Msg, "domain-alpha/contract") {
					t.Fatal(violations)
				}
			} else if len(violations) > 0 {
				t.Fatal(violations)
			}
		})
	}
}
