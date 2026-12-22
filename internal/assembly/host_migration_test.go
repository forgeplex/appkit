package assembly

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/workspace"
)

func TestHostMigration(t *testing.T) {
	legacy := packageProject(t)
	write(t, legacy, APIFile, []byte(ops+readOp))
	add, err := PlanAdd(t.Context(), legacy, "GetItem")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.Apply(t.Context(), legacy, add); err != nil {
		t.Fatal(err)
	}
	const impl = "internal/catalog/usecase_getitem.go"
	source, _, err := required(legacy, impl)
	if err != nil {
		t.Fatal(err)
	}
	write(t, legacy, impl, append(source, []byte("\nfunc(s *Service) AuthorizeGetItem(ctx context.Context, in GetItemInput) error{return errors.New(\"denied\")}\n")...))
	host, bundle := t.TempDir(), t.TempDir()
	const config = `version: 2
kind: system
system: shop
module: example.org/shop
modules: [{path: example.org/catalog, postgres: true}]
targets:
  - name: shop
    mode: postgres
`
	const old = config + `    exposure:
      catalog.GetItem: {audience: user, provider: sessions, policy: managed}
  - name: worker
    mode: command
`
	const next = config + `    http: ops
    session: {provider: sessions, policy: managed, permissions: ["catalog:read"]}
  - name: worker
    mode: command
`
	const routes = `syntax = "v2"
@server(auth: managed)
service user {
    @handler catalog.GetItem
    get /catalog/v1/items/{id} { id = path.id }
}
`
	const domain = `syntax = "v2"
domain catalog
permission read "读取"
type Key struct { ID string }
type Item struct { ID string Title string }

type Service interface { @permission(read)
    @query GetItem(Key) (Item, error)
}
`
	write(t, host, declaration, []byte(old))
	write(t, host, "cmd/shop/program.go", []byte(`package main
import ("github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
func options(entry.Flags)(bootstrap.Options,error){return bootstrap.Options{},nil}
`))
	write(t, host, "cmd/worker/program.go", []byte(`package main
import "context"
func execute(ctx context.Context,args []string)error{return ctx.Err()}
`))
	if err := Generate(t.Context(), host, false); err != nil {
		t.Fatal(err)
	}
	write(t, bundle, "domain.appkit", []byte(domain))
	preview := func(config, routes string) (Migration, error) {
		write(t, bundle, declaration, []byte(config))
		write(t, bundle, "http/ops.appkit", []byte(routes))
		return PlanHostMigration(t.Context(), host, legacy, bundle)
	}
	for _, s := range []string{strings.Replace(next, "sessions", "other", 1), strings.Replace(next, "catalog:read", "catalog:admin", 1), strings.Replace(next, "example.org/shop", "example.org/newshop", 1)} {
		if _, err := preview(s, routes); err == nil {
			t.Fatal("changed authorization or module accepted")
		}
	}
	for _, s := range []string{strings.Replace(routes, "path.id }", "path.id ... }", 1), strings.Replace(routes, "items", "merchants", 1), strings.Replace(routes, "GetItem", "ListItems", 1), strings.Replace(strings.Replace(routes, "/{id}", "", 1), "path.id", "principal.user_id", 1)} {
		if _, err := preview(next, s); err == nil {
			t.Fatal("changed operation or binding accepted")
		}
	}
	m, err := preview(next, routes)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Routes) != 1 || m.Routes[0].Target != "shop" || m.Routes[0].Permission != "catalog:read" || len(m.Changes) != 3 {
		t.Fatalf("unexpected migration: %+v %+v", m.Routes, m.Changes)
	}
	if b, _, err := required(host, declaration); err != nil || string(b) != old {
		t.Fatal("preview wrote changes")
	}
	// A host approval also binds the inspected domain revision. Changing a
	// declaration without changing its parsed semantics still expires approval.
	write(t, legacy, APIFile, []byte(ops+readOp+"# reviewed again\n"))
	revised, err := preview(next, routes)
	if err != nil || revised.Digest == m.Digest {
		t.Fatalf("stale domain approval: %v", err)
	}
	write(t, legacy, APIFile, []byte(ops+readOp))
	write(t, host, "go.mod", []byte("module example.org/shop\n"))
	if _, err := workspace.Apply(t.Context(), host, m.Plan); err == nil {
		t.Fatal("changed dependencies accepted")
	}
	fresh, err := preview(next, routes)
	if err != nil || fresh.Digest == m.Digest {
		t.Fatalf("stale migration: %v", err)
	}
	write(t, host, "cmd/shop/main.go", []byte("package main\n"))
	if _, err := preview(next, routes); err == nil {
		t.Fatal("manual generated edit accepted")
	}
	if _, err := workspace.Apply(t.Context(), host, fresh.Plan); err == nil {
		t.Fatal("overwrote manual edit")
	}
	if err := os.Remove(filepath.Join(host, "cmd/shop/main.go")); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), host, false); err != nil {
		t.Fatal(err)
	}
	fresh, err = preview(next, routes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.Apply(t.Context(), host, fresh.Plan); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), host, true); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write(t, host, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", root)))
	run(t, host, "mod", "tidy")
	run(t, host, "build", "-mod=readonly", "./...")
	again, err := preview(next, routes)
	if err != nil || !again.AlreadyApplied || len(again.Changes) != 0 {
		t.Fatalf("repeat: %v", err)
	}
}
