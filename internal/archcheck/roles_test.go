package archcheck_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/contracttest"
	"github.com/forgeplex/appkit/internal/manifest"
)

const (
	channel    = "github.com/forgeplex/domain-paychannel"
	connectors = "github.com/forgeplex/paychannel-connectors"
	sdk        = connectors + "/sdk"
	risk       = "github.com/forgeplex/domain-risk"
	invoice    = "github.com/forgeplex/psp-invoice"
	common     = "github.com/forgeplex/common-contracts/go"
	bridge     = "example.net/bridge"
)

func roleDoc(root, roles string) string {
	return "version: 1\nproject: " + root + "\nmodules:\n" + roles
}

func domainRole(root, scope string) string {
	return "  - {path: " + root + ", kind: domain, scope: " + scope + "}\n"
}

const (
	systemRole  = "  - {path: " + connectors + ", kind: system, versions: [v1.0.0]}\n"
	sdkRole     = "  - {path: " + sdk + ", kind: library, versions: [v1.0.0]}\n"
	productRole = "  - {path: " + invoice + ", kind: domain, scope: product, versions: [v1.0.0], contractVersions: [v0.3.0]}\n"
	systemDoc   = "version: 2\nkind: system\nsystem: connectors\nmodule: " + connectors + "\n"
)

func roleMod(root, req string) string {
	return "module " + root + "\n\ngo 1.27.4\n" + req
}

func roleDomain(name string) string {
	return "version: 2\nkind: domain\ndomain: sample\nmodule: " + name + "\n"
}

func runRoles(t *testing.T, dir, roles string) string {
	t.Helper()
	cfg, err := archcheck.LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roles, err = manifest.ParseModuleRoles([]byte(roleDoc(cfg.Module, roles)), cfg.Project)
	if err != nil {
		t.Fatal(err)
	}
	vs, _, err := archcheck.RunWithAdvice(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var messages []string
	for _, v := range vs {
		if v.RuleID == archcheck.ModuleBoundary {
			messages = append(messages, v.String())
		}
	}
	return strings.Join(messages, "\n")
}

func TestModuleRoles(t *testing.T) {
	const (
		reqSystem   = "require " + connectors + " v1.0.0\n"
		reqSDK      = "require " + sdk + " v1.0.0\n"
		reqProduct  = "require " + invoice + "/contract v0.3.0\n"
		allowSystem = "allowRequires: [" + connectors + "]\nlibraries: [" + connectors + "/client]\n"
		allowSDK    = "allowRequires: [" + sdk + "]\nlibraries: [" + sdk + "/client]\n"
	)
	for _, tc := range []struct {
		name, root, decl, roles, req, subreq, sdkReq, sdkGo, imp, file string
		want                                                           []string
	}{
		{name: "allowRequires and libraries cannot authorize System", root: channel, decl: allowSystem,
			roles: systemRole, req: reqSystem, imp: connectors + "/client", file: "gen/dto/client.gen.go",
			want: []string{channel + " -> " + connectors + "@v1.0.0", "kind=system", "gen/dto/client.gen.go:2:"}},
		{name: "contract test", root: channel, decl: allowSystem, roles: systemRole, subreq: reqSystem,
			imp: connectors + "/client", file: "contract/api/client_test.go",
			want: []string{"contract/go.mod:4:", channel + "/contract -> " + connectors, "contract/api/client_test.go:2:", "kind=system"}},
		{name: "product domain with nonstandard name", root: risk, roles: productRole,
			decl: "allowRequires: [" + invoice + "]\n", req: "require " + invoice + " v1.0.0\n",
			want: []string{risk + " -> " + invoice + "@v1.0.0", "scope=product kind=domain"}},
		{name: "product contract via packages", root: risk, roles: productRole, req: reqProduct,
			decl: "packages: [{path: " + invoice + "/contract/bill}]\n", imp: invoice + "/contract/bill", file: "internal/sample/bill_test.go",
			want: []string{risk + " -> " + invoice + "/contract@v0.3.0", "scope=product kind=contract", "internal/sample/bill_test.go:2:"}},
		{name: "independent SDK", root: channel, roles: systemRole + sdkRole, req: reqSDK,
			decl: allowSDK, imp: sdk + "/client", file: "internal/sample/client_test.go"},
		{name: "similar path is not SDK", root: channel, roles: systemRole + sdkRole, req: reqSDK,
			imp: sdk + "2/client", file: "gen/http/wire.go", want: []string{"sdk2/client 未找到选中模块"}},
		{name: "SDK brings back System", root: channel, decl: allowSDK, roles: systemRole + sdkRole,
			req: reqSDK + "require " + connectors + " v1.0.0 // indirect\n", sdkReq: reqSystem,
			want: []string{channel + " -> " + sdk + "@v1.0.0 -> " + connectors + "@v1.0.0", "kind=system"}},
		{name: "SDK import only", root: channel, decl: allowSDK, roles: systemRole + sdkRole, req: reqSDK,
			sdkGo: "package client\nimport _ \"" + connectors + "/client\"\n",
			want:  []string{sdk + "@v1.0.0", "sdk_test.go:2", connectors + "/client 未找到选中模块"}},
		{name: "indirect contract through SDK", root: risk, decl: allowSDK, roles: productRole + sdkRole,
			subreq: reqSDK, sdkReq: reqProduct, want: []string{risk + "/contract -> " + sdk + "@v1.0.0 -> " + invoice + "/contract@v0.3.0", "scope=product"}},
		{name: "shared contract", root: risk, decl: "contracts: " + common + "\npackages: [{path: " + common + "/pay}]\n",
			roles: "  - {path: " + common + ", kind: contract, scope: shared, versions: [v0.7.0]}\n",
			req:   "require " + common + " v0.7.0\n", imp: common + "/pay", file: "internal/sample/pay_test.go"},
		{name: "missing metadata", root: channel, req: reqSystem, want: []string{connectors + "@v1.0.0", "缺少模块角色"}},
		{name: "conflict", root: channel, roles: strings.Replace(systemRole, "system", "library", 1), req: reqSystem, want: []string{".appkit.yml", "kind=system", "kind=library", "冲突"}},
		{name: "replace", root: channel, roles: systemRole, req: reqSystem + "replace " + connectors + " => ../other\n", want: []string{"replace"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := contracttest.New(t)
			files := map[string]string{
				".appkit.yml":            roleDomain(tc.root) + tc.decl,
				"go.mod":                 roleMod(tc.root, tc.req),
				"contract/go.mod":        roleMod(tc.root+"/contract", tc.subreq),
				"contract/contract.yaml": "version: 1\noperations: []\n",
			}
			if tc.file != "" {
				files[tc.file] = fmt.Sprintf("package sample\nimport _ %q\n", tc.imp)
			}
			dir := writeRepo(t, files)
			for _, d := range []string{dir, filepath.Join(dir, "contract")} {
				cache.Pin(t, d, connectors, "v1.0.0", map[string]string{".appkit.yml": systemDoc})
				cache.Pin(t, d, invoice, "v1.0.0", map[string]string{".appkit.yml": roleDomain(invoice)})
				cache.Pin(t, d, invoice+"/contract", "v0.3.0", map[string]string{"bill/bill.go": "package bill\n"})
				cache.Pin(t, d, common, "v0.7.0", map[string]string{"pay/pay.go": "package pay\n"})
				src := map[string]string{"go.mod": roleMod(sdk, tc.sdkReq), "client/client.go": "package client\n"}
				if tc.sdkGo != "" {
					src["client/sdk_test.go"] = tc.sdkGo
				}
				cache.Pin(t, d, sdk, "v1.0.0", src)
			}
			got := runRoles(t, dir, domainRole(tc.root, "shared")+tc.roles)
			if tc.want == nil && got != "" {
				t.Fatal(got)
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in %s", want, got)
				}
			}
		})
	}
}

func TestRolesSelectedVersion(t *testing.T) {
	cache := contracttest.New(t)
	dir := writeRepo(t, map[string]string{
		".appkit.yml":            roleDomain(channel),
		"go.mod":                 roleMod(channel, "require "+sdk+" v0.1.0\nrequire "+bridge+" v1.0.0\n"),
		"contract/go.mod":        roleMod(channel+"/contract", "require "+sdk+" v0.1.0\n"),
		"contract/contract.yaml": "version: 1\noperations: []\n",
	})
	cache.Pin(t, dir, bridge, "v1.0.0", map[string]string{"go.mod": roleMod(bridge, "require "+sdk+" v1.0.0\n")})
	cache.Pin(t, dir, sdk, "v1.0.0", map[string]string{})
	cache.Pin(t, dir, sdk, "v0.1.0", map[string]string{})
	cache.Pin(t, filepath.Join(dir, "contract"), sdk, "v0.1.0", map[string]string{})
	roles := domainRole(channel, "shared") + strings.Replace(sdkRole, "v1.0.0", "v0.1.0", 1)
	got := runRoles(t, dir, roles)
	if !strings.Contains(got, sdk+"@v1.0.0") || !strings.Contains(got, "未覆盖选中版本") || strings.Contains(got, "contract/go.mod") {
		t.Fatal(got)
	}
	roles = strings.Replace(roles, "[v0.1.0]", "[v0.1.0, v1.0.0]", 1)
	if got := runRoles(t, dir, roles); got != "" {
		t.Fatal(got)
	}
	if err := os.Remove(filepath.Join(dir, "go.sum")); err != nil {
		t.Fatal(err)
	}
	if got := runRoles(t, dir, roles); !strings.Contains(got, "go.sum 缺少") {
		t.Fatal(got)
	}
}

func TestSystemCannotHideDomainBackEdge(t *testing.T) {
	const host = "github.com/forgeplex/shop"
	dir := writeRepo(t, map[string]string{
		".appkit.yml": "version: 2\nkind: system\nsystem: shop\nmodule: " + host + "\nmodules: [{path: " + risk + "}]\n",
		"go.mod":      roleMod(host, "require "+risk+" v1.0.0\n"),
	})
	cache := contracttest.New(t)
	cache.Pin(t, dir, risk, "v1.0.0", map[string]string{
		".appkit.yml": roleDomain(risk),
		"go.mod":      roleMod(risk, "require "+bridge+" v1.0.0\n"),
	})
	cache.Pin(t, dir, bridge, "v1.0.0", map[string]string{"go.mod": roleMod(bridge, "require "+host+" v1.0.0\n")})
	roles := "  - {path: " + host + ", kind: system}\n  - {path: " + risk + ", kind: domain, scope: shared, versions: [v1.0.0]}\n"
	got := runRoles(t, dir, roles)
	if !strings.Contains(got, host+" -> "+risk+"@v1.0.0 -> "+bridge+"@v1.0.0 -> "+host) || !strings.Contains(got, "kind=system") {
		t.Fatal(got)
	}
	// Even if Go prunes its requirements, the immediate intermediary of
	// a verified domain cannot be treated as a harmless third-party leaf.
	if err := os.Remove(filepath.Join(string(cache), "cache/download", bridge, "@v/v1.0.0.mod")); err != nil {
		t.Fatal(err)
	}
	if got := runRoles(t, dir, roles); !strings.Contains(got, bridge+"@v1.0.0: 离线缓存缺少") || strings.Contains(got, "禁止依赖") {
		t.Fatal(got)
	}
}

// The file proxy for an ordinary pruned build may contain a leaf's .info
// without its .mod. That must not obscure a managed edge in the same graph.
func TestModuleRolesPrunedMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, leaf, want string
	}{
		{"third party leaf", "example.net/unused", ""},
		{"managed leaf", connectors, "离线缓存缺少"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := contracttest.New(t)
			dir := writeRepo(t, map[string]string{
				".appkit.yml":            roleDomain(channel),
				"go.mod":                 roleMod(channel, "require "+bridge+" v1.0.0\n"),
				"contract/go.mod":        roleMod(channel+"/contract", ""),
				"contract/contract.yaml": "version: 1\noperations: []\n",
			})
			cache.Pin(t, dir, bridge, "v1.0.0", map[string]string{"go.mod": roleMod(bridge, "require "+tc.leaf+" v1.0.0\n")})
			files := map[string]string{}
			if tc.leaf == connectors {
				files[".appkit.yml"] = systemDoc
			}
			cache.Pin(t, dir, tc.leaf, "v1.0.0", files)
			if err := os.Remove(filepath.Join(string(cache), "cache/download", tc.leaf, "@v/v1.0.0.mod")); err != nil {
				t.Fatal(err)
			}
			got := runRoles(t, dir, domainRole(channel, "shared")+systemRole)
			if (tc.want == "" && got != "") || !strings.Contains(got, tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

func TestModuleRolesRequireOriginalModSum(t *testing.T) {
	dir := writeRepo(t, map[string]string{
		".appkit.yml":            roleDomain(channel),
		"go.mod":                 roleMod(channel, "require "+sdk+" v1.0.0\n"),
		"contract/go.mod":        roleMod(channel+"/contract", ""),
		"contract/contract.yaml": "version: 1\noperations: []\n",
	})
	cache := contracttest.New(t)
	cache.Pin(t, dir, sdk, "v1.0.0", map[string]string{})
	roles := domainRole(channel, "shared") + sdkRole
	file := filepath.Join(dir, "go.sum")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	zip, _, ok := strings.Cut(string(raw), sdk+" v1.0.0/go.mod ")
	if !ok {
		t.Fatal("missing fixture checksum")
	}
	for _, data := range []string{zip, zip + sdk + " v1.0.0/go.mod " + strings.Fields(zip)[2] + "\n"} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		got := runRoles(t, dir, roles)
		if !strings.Contains(got, "go.sum") || strings.Contains(got, "禁止依赖") {
			t.Fatalf("expected checksum failure, got %q", got)
		}
		if after, err := os.ReadFile(file); err != nil || string(after) != data {
			t.Fatal("modified go.sum", err)
		}
	}
}
