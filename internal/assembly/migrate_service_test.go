package assembly

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/workspace"
)

const localSource = "contract/catalog.appkit"

func TestLocalServiceMigration(t *testing.T) {
	const facts = `events:
  - {name: Created, topic: catalog.created, fields: [{name: id, type: string, required: true}]}
errors:
  - {code: INVALID_ENTRY, status: 400, message: invalid entry}
`
	for _, tc := range []struct{ name, config, api string }{
		{"empty", project, empty},
		{"explicit-empty-protocols", project, empty + "protocols: []\n"},
		{"read", project, ops + readOp},
		{"rules", project, ops + readOp + "    rules: {id: {}, title: {fields: {text: {max_length: 20}}}}\n"},
		{"confirmation", project + "tenant: true\n", ops + strings.Replace(writeOp, "inbox: catalog.item.create.v1", "confirmation: approve_item", 1)},
		{"exposure", project + inspectionExposure, ops + readOp + writeOp + typedRoutes + facts},
		{"protocol", project + "exposure:\n  catalog.Export: {audience: user}\n", empty + strings.Replace(typedRoutes, "public: true", "permission: catalog:read", 1)},
		{"scope", sharedProject, sharedAPI()},
		{"rpc", rpcProject, ops + readOp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, declaration, []byte(tc.config))
			write(t, dir, APIFile, []byte(tc.api))
			if tc.name == "rpc" {
				write(t, dir, "contract/greet/contract.yaml", []byte(rpcSource))
			}
			if tc.name == "exposure" {
				write(t, dir, "contract/fixturev2/contract.yaml", []byte(published))
			}
			if err := Generate(t.Context(), dir, false); err != nil {
				t.Fatal(err)
			}
			m, _, err := readSources(dir)
			if err != nil {
				t.Fatal(err)
			}
			before, err := Inspect(dir, m.Project)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := PlanSyntaxMigration(t.Context(), dir)
			if err != nil || preview.Digest == "" || len(preview.Changes) != 2 {
				t.Fatal(preview.Changes, err)
			}
			for _, change := range preview.Changes {
				if change.Path == APIFile && change.Operation == workspace.OperationDelete || change.Path == localSource && change.Operation == workspace.OperationCreate {
					continue
				}
				t.Fatal(change)
			}
			if data, _, err := required(dir, APIFile); err != nil || string(data) != tc.api {
				t.Fatal("preview changed contract", err)
			}
			again, err := PlanSyntaxMigration(t.Context(), dir)
			if err != nil || again.Digest != preview.Digest {
				t.Fatal("unstable preview", err)
			}
			if _, err := workspace.Apply(t.Context(), dir, preview.Plan); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, APIFile)); !os.IsNotExist(err) {
				t.Fatal("legacy contract still present", err)
			}
			data, _, err := required(dir, localSource)
			if err != nil || !bytes.Contains(data, []byte("service catalog")) {
				t.Fatal("missing local service", err)
			}
			if err := FormatSources(t.Context(), dir, true); err != nil {
				t.Fatal(err)
			}
			done, err := PlanSyntaxMigration(t.Context(), dir)
			if err != nil || !done.AlreadyApplied || len(done.Changes) != 0 {
				t.Fatal(done.Changes, err)
			}
			after, err := Inspect(dir, m.Project)
			if err != nil || len(after.Problems) != 0 || !reflect.DeepEqual(before.Files, after.Files) || !reflect.DeepEqual(before.Access, after.Access) {
				t.Fatalf("render or access changed: %v %v", err, after.Problems)
			}
			inv, err := InspectMigration(t.Context(), dir, "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range inv.Baseline.Entries {
				if row.Kind != "rpc" && (row.Source != localSource || row.Next == "preview") {
					t.Fatal(row)
				}
			}
			if tc.name == "exposure" {
				row := inventoryEntry(t, inv.Baseline, "catalogd", "GetItem", "mounted")
				if row.Permission != "catalog:read" || row.Path != "/catalog/v1/items/{id}" || row.Provider != "sessions" || row.Policy != "managed" || row.Bind["id"] != "path.id" {
					t.Fatal(row)
				}
				if len(after.ErrorDeclarations) != 2 || after.ErrorDeclarations[1].File != localSource {
					t.Fatal(after.ErrorDeclarations)
				}
			}
		})
	}
}

func TestLocalServiceMigrationGuards(t *testing.T) {
	dir := packageProject(t)
	api := []byte(ops + readOp)
	write(t, dir, APIFile, api)
	if _, err := PlanSyntaxMigration(t.Context(), dir); err == nil {
		t.Fatal("accepted missing baseline")
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanSyntaxMigration(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	const file = "internal/catalog/op_getitem.gen.go"
	data, _, err := required(dir, file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, file, mark(file, []byte("package catalog\n")))
	if _, err := workspace.Apply(t.Context(), dir, plan.Plan); err == nil {
		t.Fatal("stale output accepted")
	}
	if _, err := PlanSyntaxMigration(t.Context(), dir); err == nil || !strings.Contains(err.Error(), file) {
		t.Fatal("accepted generated drift", err)
	}
	write(t, dir, file, data)
	m, _, err := readSources(dir)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := gen.MigrateDomainSource(m.Project, api)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PlanDomainMigration(t.Context(), dir, candidate); err == nil || !strings.Contains(err.Error(), "host-bound") {
		t.Fatal("local service accepted as host interface", err)
	}
	write(t, dir, localSource, candidate)
	if _, err := PlanSyntaxMigration(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "coexist") {
		t.Fatal("accepted mixed contracts", err)
	}
	if err := os.Remove(filepath.Join(dir, APIFile)); err != nil {
		t.Fatal(err)
	}
	write(t, dir, declaration, []byte(project+inspectionExposure))
	write(t, dir, localSource, []byte("syntax = \"v2\"\n\ndomain catalog\n"))
	if _, err := Plan(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "exposure") {
		t.Fatal("accepted exposure for split declarations", err)
	}
}

func TestLocalServiceEquivalence(t *testing.T) {
	service := func() model {
		return model{
			Operations:  []operation{{Name: "Read", Permission: "catalog:read"}},
			Protocols:   []protocol{{Name: "Export", When: "Enabled"}},
			Permissions: map[string]bool{"catalog:read": false},
			SDK:         map[string][]byte{"openapi.yaml": []byte("api")},
			events:      []gen.EventDeclaration{{Topic: "catalog.read", Source: APIFile}},
			errors:      []gen.ErrorDeclaration{{Code: "MISSING", Status: 404, File: APIFile, Line: 3}},
		}
	}
	for _, change := range []func(*model){
		func(m *model) { m.localService = false },
		func(m *model) { m.Operations[0].Permission = "" },
		func(m *model) { m.Protocols[0].When = "" },
		func(m *model) { m.Permissions["catalog:read"] = true },
		func(m *model) { delete(m.SDK, "openapi.yaml") },
		func(m *model) { m.events[0].Topic = "catalog.write" },
		func(m *model) { m.errors[0].Status = 403 },
	} {
		old, next := service(), service()
		next.localService = true
		next.events[0].Source = localSource
		next.errors[0].File, next.errors[0].Line = localSource, 20
		if !sameLocalService(old, next) || old.errors[0].Line != 3 || next.events[0].Source != localSource {
			t.Fatal("moving declarations must preserve diagnostics and semantics")
		}
		change(&next)
		if sameLocalService(old, next) {
			t.Fatal("accepted changed service")
		}
	}
}
