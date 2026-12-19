package acceptance

import (
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicInspection(t *testing.T) {
	const spec = `version: 1
operations:
  - name: InspectItem
    resource: catalog/v1/items
    action: inspect
    input: {token: body.token}
    rules: {token: {sensitive: true, max_length: 32}}
    output: [title]
    public: true
`
	p := &manifest.Project{Kind: "domain", Domain: "catalog", Module: "example.test/catalog"}
	for _, change := range [][2]string{
		{"body.token", "query.token"}, {"token: body.token", "token: body.token, id: body.id"},
		{"max_length: 32", "max_length: 0"}, {"max_length: 32", "max_length: 8193"},
		{"sensitive: true", "optional: true, sensitive: true"}, {"sensitive: true", "sensitive: false"},
		{"public: true", "permission: catalog:read"}, {"[title]", "[token]"}, {"inspect", "create"},
		{"public: true", "public: true\n    inbox: catalog.item.inspect.v1"},
	} {
		if _, err := assembly.Render(p, []byte(strings.Replace(spec, change[0], change[1], 1))); err == nil {
			t.Fatal(change)
		}
	}
	if _, err := assembly.Render(p, []byte(strings.Replace(spec, "max_length: 32", "max_length: 8192", 1))); err != nil {
		t.Fatal(err)
	}
	w := newWorkspace(t)
	d := w.project(t, "catalog", false, false)
	write(t, filepath.Join(d, assembly.APIFile), []byte(spec))
	if err := assembly.Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(d, "internal/catalog/usecase_inspectitem.go"), []byte(`package catalog
import("context";"github.com/forgeplex/appkit/apperr")
func(s *Service)inspectItem(ctx context.Context,in InspectItemInput)(InspectItemOutput,error){
 if in.Token!="private"{return InspectItemOutput{},apperr.PermissionDenied("invalid grant")}
 return InspectItemOutput{Title:"match"},nil
}`))
	write(t, filepath.Join(d, "internal/catalog/usecase_inspectitem_test.go"), render(t, "managed_inspect_test.go.tmpl", nil))
	w.validate(t, d)
}
