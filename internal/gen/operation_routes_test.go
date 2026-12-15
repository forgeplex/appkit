package gen

import (
	"strings"
	"testing"
)

func TestResourceRoutes(t *testing.T) {
	for _, tc := range []struct {
		action, pattern string
		status          int
	}{
		{"read", "GET /catalog/v1/items/{id}", 200},
		{"create", "POST /catalog/v1/items", 201},
		{"replace", "PUT /catalog/v1/items/{id}", 200},
		{"patch", "PATCH /catalog/v1/items/{id}", 200},
		{"delete", "DELETE /catalog/v1/items/{id}", 200},
		{"action.approve", "POST /catalog/v1/items/{id}/actions/approve", 200},
	} {
		o := Operation{Name: "Op", Action: tc.action, Resource: "catalog/v1/items", Input: map[string]string{}, Output: []string{"id"}, Permission: "catalog:manage"}
		if strings.Contains(tc.pattern, "{id}") {
			o.Input["id"] = "path.id"
		}
		d := &contractDoc{Operations: []Operation{o}}
		if err := prepareOperations(d); err != nil {
			t.Fatal(tc.action, err)
		}
		op := d.Operations[0]
		if op.Pattern() != tc.pattern || op.Success != tc.status || op.Write() != (tc.action != "read") {
			t.Fatal(op)
		}
		if tc.action == "delete" {
			op.Input["title"] = "body.title"
			if op.validate("catalog") == nil {
				t.Fatal("DELETE body")
			}
		}
	}
	for _, bad := range []string{"action.create", "action.search", "post", "patch/other", "action.", "action.read", ""} {
		o := Operation{Resource: "catalog/v1/items", Action: bad}
		if o.route("catalog") == nil {
			t.Fatal(bad)
		}
	}
}

func TestCommandSnapshotFields(t *testing.T) {
	command := Operation{Name: "CreateItem", Action: "create", Resource: "catalog/v1/items", Input: map[string]string{"title": "body.label"}, Output: []string{"id"}, Permission: "catalog:create"}
	for _, tc := range []struct{ key, typ string }{
		{"title", "string"}, {"label", "string"}, {"id", "string"}, {"bad-name", "string"}, {"head", "int64; var injected string"}, {"db", "*Writer"},
	} {
		o := command
		o.Snapshot = map[string]string{tc.key: tc.typ}
		if err := prepareOperations(&contractDoc{Operations: []Operation{o}}); err == nil || !strings.Contains(err.Error(), "snapshot") {
			t.Fatalf("%v: %v", tc, err)
		}
	}
	command.Snapshot = map[string]string{"head_seq": "int64", "provider": "string", "active": "bool"}
	if err := prepareOperations(&contractDoc{Operations: []Operation{command}}); err != nil {
		t.Fatal(err)
	}
	command.Inbox = "catalog.item.create.v1"
	if err := prepareOperations(&contractDoc{Operations: []Operation{command}}); err == nil || !strings.Contains(err.Error(), "snapshot") {
		t.Fatal(err)
	}
	command.Inbox = ""
	command.Action = "read"
	command.Input = map[string]string{"id": "path.id"}
	if err := prepareOperations(&contractDoc{Operations: []Operation{command}}); err == nil || !strings.Contains(err.Error(), "snapshot") {
		t.Fatal(err)
	}
}
