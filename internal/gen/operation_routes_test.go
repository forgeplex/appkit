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
	for _, bad := range []string{"action.create", "post", "patch/other", "action.", "action.read", ""} {
		o := Operation{Resource: "catalog/v1/items", Action: bad}
		if o.route("catalog") == nil {
			t.Fatal(bad)
		}
	}
}
