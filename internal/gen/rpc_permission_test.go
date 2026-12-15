package gen

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRPCPermission(t *testing.T) {
	dir := newTransportFixture(t)
	for _, version := range []int{1, 2} {
		kind := ""
		file := "wrap.gen.go"
		if version == 2 {
			kind = "    kind: unary\n"
			file = "client_v2.gen.go"
		}
		source := fmt.Sprintf(`version: %d
package: catalog
system: catalog
methods:
  - name: Create
    doc: Create item.
    path: /catalog/create
%s    internalRPC: tenant
    permission: catalog:manage
    response: [{name: id, type: string}]
  - name: Remove
    doc: Remove item.
    path: /catalog/remove
%s    internalRPC: tenant
    permission: catalog:remove
`, version, kind, kind)
		files, err := RenderContractSource("rpc.yaml", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, fmt.Sprintf("v%d", version))
		if err := os.Mkdir(out, 0700); err != nil {
			t.Fatal(err)
		}
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(out, name), content, 0600); err != nil {
				t.Fatal(err)
			}
		}
		suffix, limits := "", "0"
		if version == 2 {
			suffix, limits = "V2", "TimeoutsV2{}"
		}
		exercise := fmt.Sprintf(`package catalog
import (
 "context"
 "testing"
 "time"
 "github.com/forgeplex/appkit"
 "github.com/forgeplex/appkit/apperr"
 "github.com/forgeplex/appkit/callctx"
)
type provider struct {
 Service%[1]s
 calls int
}
func (p *provider) Remove(ctx context.Context) error {
 p.calls++
 if !appkit.Check(ctx, "catalog:remove") || appkit.Check(ctx, "catalog:manage") { return apperr.PermissionDenied("unexpected grant") }
 return nil
}
func TestGeneratedDelegation(t *testing.T) {
 p:=new(provider)
 svc:=WrapService%[1]s(p,%[2]s)
 ctx:=callctx.With(t.Context(), callctx.Meta{TenantID:"tenant"})
 if err:=svc.Remove(ctx); !apperr.Is(err,apperr.CodePermissionDenied)||p.calls!=0{t.Fatal("caller only",err,p.calls)}
 principal:=appkit.ServicePrincipal{Issuer:"issuer", Subject:"subject", TenantID:"tenant", Audience:[]string{"catalog"}, ExpiresAt:time.Now().Add(time.Minute), OperationPermissions:[]string{"catalog:manage"}}
 if err:=svc.Remove(appkit.WithServicePrincipal(ctx,principal)); !apperr.Is(err,apperr.CodePermissionDenied) || p.calls!=0 {t.Fatal("wrong permission",err,p.calls)}
 principal.OperationPermissions=append(principal.OperationPermissions,"catalog:remove")
 if err:=svc.Remove(appkit.WithServicePrincipal(ctx,principal)); err!=nil || p.calls!=1 {t.Fatal("remove",err,p.calls)}
}
`, suffix, limits)
		if err := os.WriteFile(filepath.Join(out, "permission_test.go"), []byte(exercise), 0600); err != nil {
			t.Fatal(err)
		}
		if version == 1 {
			local := strings.Replace(source, "version: 1", "version: 1\nmode: inprocess", 1)
			if _, err := RenderContractSource("bad.yaml", []byte(local)); err == nil {
				t.Fatal("inprocess must reject internalRPC")
			}
			local = strings.ReplaceAll(local, "    internalRPC: tenant\n", "")
			pkg, err := RenderPublishedPackage("local.yaml", []byte(local), "catalog")
			if err != nil {
				t.Fatal(err)
			}
			if len(pkg.Internal) != 0 {
				t.Fatal("inprocess exported bindings", pkg.Internal)
			}
			for _, name := range []string{"client.gen.go", "server.gen.go", "openapi.yaml"} {
				if _, ok := pkg.Files[name]; ok {
					t.Fatal("inprocess exported", name)
				}
			}
			if _, err := RenderContractSource("bad.yaml", []byte(strings.Replace(local, "catalog:manage", "other:manage", 1))); err == nil {
				t.Fatal("foreign permission")
			}
			if err := CheckContractCompatibilitySources("old", []byte(local), "new", []byte(strings.Replace(local, "    permission: catalog:manage\n", "", 1))); !errors.Is(err, ErrContractIncompatible) || !strings.Contains(err.Error(), "rpc_permission_changed") {
				t.Fatal("local permission removal", err)
			}
			localDir := filepath.Join(dir, "local")
			if err := os.Mkdir(localDir, 0700); err != nil {
				t.Fatal(err)
			}
			for name, content := range pkg.Files {
				if err := os.WriteFile(filepath.Join(localDir, name), content, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(localDir, "permission_test.go"), []byte(exercise), 0600); err != nil {
				t.Fatal(err)
			}
		}
		code := string(files[file])
		if strings.Count(code, "delegation.Call(") != 2 || !strings.Contains(code, `"Create", "catalog:manage"`) || !strings.Contains(code, `"Remove", "catalog:remove"`) {
			t.Fatalf("missing grants v%d: %s", version, code)
		}
		for _, invalid := range []string{strings.Replace(source, "catalog:manage", "null", 1), strings.Replace(source, "catalog:manage", "other:manage", 1), strings.Replace(source, "internalRPC: tenant", "internalRPC: service", 1), strings.Replace(source, "internalRPC: tenant", "", 1)} {
			if _, err := RenderContractSource("bad.yaml", []byte(invalid)); err == nil {
				t.Fatal("invalid authority", version)
			}
		}
		pkg, err := RenderPublishedPackage("rpc.yaml", []byte(source), "catalog")
		if err != nil || len(pkg.Internal) != 2 || pkg.Internal[0].Access() != "internal tenant permission=catalog:manage" {
			t.Fatal(pkg, err)
		}
		if _, err := RenderContractSource("typo.yaml", []byte(strings.Replace(source, "permission:", "permision:", 1))); err == nil {
			t.Fatal("unrecognized permission key")
		}
		changed := strings.Replace(source, "catalog:manage", "catalog:archive", 1)
		if err := CheckContractCompatibilitySources("old", []byte(source), "new", []byte(changed)); !errors.Is(err, ErrContractIncompatible) || !strings.Contains(err.Error(), "rpc_permission_changed") {
			t.Fatal("permission change", version, err)
		}
	}
	runTransportFixture(t, dir)
}
