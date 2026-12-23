package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

const splitSystem = `version: 2
kind: system
system: shop
module: github.com/forgeplex/shop
targets: [{name: shop, mode: embedded}]
adapters: {composition: [internal/assembly]}
modules:
- path: github.com/forgeplex/domain-users
- path: github.com/forgeplex/domain-orders
packages:
- path: github.com/forgeplex/domain-users/contract/users
- path: github.com/forgeplex/domain-orders/contract/orders
deployment:
  target: shop
  modules:
  - {path: github.com/forgeplex/domain-users, field: users, role: control}
  - {path: github.com/forgeplex/domain-orders, field: orders, role: worker}
  clients:
  - {package: github.com/forgeplex/domain-users/contract/users, field: users, type: ServiceV2}
  - {package: github.com/forgeplex/domain-orders/contract/orders, field: orders, type: ServiceV2}
`

func TestDeploymentRoles(t *testing.T) {
	p, err := manifest.ParseV2([]byte(splitSystem))
	if err != nil {
		t.Fatal(err)
	}
	files, err := Render(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	body := string(files[deploymentFile])
	for _, want := range []string{`role == "all" || role == "worker"`, `role != "control"`, "client0.NewSecureClientV2", "appkit.Remote", "domain1.Module(opts.orders)"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
	for _, tc := range [][2]string{{"target: shop", "target: missing"}, {"role: worker", "role: control"}, {"role: worker", "role: all"}, {"field: orders", "field: users"}, {"type: ServiceV2", "type: StreamingServiceV2"}, {"mode: embedded", "mode: command"}, {"contract/users, field", "contract/unknown, field"}} {
		if _, err := manifest.ParseV2([]byte(strings.Replace(splitSystem, tc[0], tc[1], 1))); err == nil {
			t.Errorf("accepted %s", tc[1])
		}
	}
}

func TestRetireDeploymentRespectsOwnership(t *testing.T) {
	p, err := manifest.ParseV2([]byte(splitSystem))
	if err != nil {
		t.Fatal(err)
	}
	files, err := Render(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, tc := range []struct {
		body   []byte
		remove bool
	}{
		{[]byte("package assembly\n"), false},
		{append([]byte(string(files[deploymentFile])), []byte("// changed\n")...), false},
		{files[deploymentFile], true},
	} {
		write(t, dir, deploymentFile, tc.body)
		out := make(map[string][]byte)
		if err := retireTargets(dir, p, out, nil); err != nil {
			t.Fatal(err)
		}
		if data, ok := out[deploymentFile]; ok != tc.remove || data != nil {
			t.Fatal("wrong retirement decision")
		}
	}
}
