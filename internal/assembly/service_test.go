package assembly

import (
	"reflect"
	"strings"
	"testing"
)

// Keep independent examples: the declaration reader must preserve access,
// generated output and SDK semantics without transforming either source.
func TestLocalServiceDeclarations(t *testing.T) {
	const root = "contract/catalog.appkit"
	const read = `type Key struct {ID string}
 type Item struct { ID string Title string }
 type Service interface { @permission(read) @query GetItem(Key) (Item,error) }
 service catalog { @handler GetItem get /catalog/v1/items/{id} }`
	const both = `type Key struct { ID string }
 type Item struct { ID string Title string }
 type Request struct { ID string Code string Title string }
 type Service interface {
  @permission(read) @query GetItem(Key) (Item,error)
  @permission(create) @inbox("catalog.item.create.v1") @command CreateItem(Request) (Item,error)
 }
 service catalog {
  @handler GetItem get /catalog/v1/items/{id}
  @handler CreateItem post /catalog/v1/items { id=body.key title=body.title code=query.code }
  @protocol Export { @public get "/catalog/export" }
 }`
	const facts = `events:
  - {name: Created, topic: catalog.created, fields: [{name: id, type: string, required: true}]}
errors:
  - {code: INVALID_ENTRY, status: 400, message: invalid entry}
`
	for _, tc := range []struct{ name, config, yaml, dsl string }{
		{"empty", project, empty, "service catalog {}"},
		{"read", project, ops + readOp, read},
		{"exposure", project + inspectionExposure, ops + readOp + writeOp + typedRoutes + facts, both + `
 event Created "catalog.created" {id "string" required}
 error INVALID_ENTRY 400 "invalid entry"`},
		{"protocol", project + "exposure:\n  catalog.Export: {audience: user}\n", empty + strings.Replace(typedRoutes, "public: true", "permission: catalog:read", 1), `service catalog { @protocol Export { @permission("catalog:read") get "/catalog/export" } }`},
		{"rpc", rpcProject, ops + readOp, read},
		{"confirmation", project + "tenant: true\n", ops + readOp + strings.Replace(writeOp, "inbox: catalog.item.create.v1", "confirmation: approve_item", 1) + typedRoutes, strings.Replace(both, `@inbox("catalog.item.create.v1")`, `@confirmation(approve_item)`, 1)},
		{"scope", sharedProject, sharedAPI(), strings.NewReplacer("@permission(read)", "@public", `@inbox("catalog.item.create.v1")`, `@sharedWhen(code,"global","catalog:manage-global")`, "Code string", "Code string `validate:\"oneof=tenant global\"`").Replace(both)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after := t.TempDir(), t.TempDir()
			for _, dir := range []string{before, after} {
				write(t, dir, declaration, []byte(tc.config))
				if tc.name == "rpc" {
					write(t, dir, "contract/greet/contract.yaml", []byte(rpcSource))
				}
				if tc.name == "exposure" {
					write(t, dir, "contract/fixturev2/contract.yaml", []byte(published))
				}
			}
			write(t, before, APIFile, []byte(tc.yaml))
			write(t, after, root, []byte("syntax=\"v2\" domain catalog "+tc.dsl))
			build := func(dir string) Report {
				t.Helper()
				if err := Generate(t.Context(), dir, false); err != nil {
					t.Fatal(err)
				}
				if err := Generate(t.Context(), dir, true); err != nil {
					t.Fatal(err)
				}
				m, _, err := readSources(dir)
				if err != nil {
					t.Fatal(err)
				}
				out, err := Inspect(dir, m.Project)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			old, current := build(before), build(after)
			if !reflect.DeepEqual(old.Files, current.Files) || !reflect.DeepEqual(old.Access, current.Access) {
				t.Fatal("generated output or access changed")
			}
			inv, err := InspectMigration(t.Context(), before, "", after, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range inv.Candidate.Entries {
				if row.Kind != "rpc" && row.Source != root {
					t.Fatal(row)
				}
			}
			if tc.name == "exposure" {
				row := inventoryEntry(t, *inv.Candidate, "catalogd", "GetItem", "mounted")
				if row.Permission != "catalog:read" || row.Path != "/catalog/v1/items/{id}" || row.Provider != "sessions" || row.Policy != "managed" || row.Bind["id"] != "path.id" {
					t.Fatal(row)
				}
				if len(current.ErrorDeclarations) != 2 || current.ErrorDeclarations[1].File != root {
					t.Fatal(current.ErrorDeclarations)
				}
			}
		})
	}
}
