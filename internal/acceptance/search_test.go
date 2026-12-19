package acceptance

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
)

func TestSensitiveSearch(t *testing.T) {
	const spec = `version: 1
operations:
  - name: SearchItems
    resource: catalog/v1/items
    action: search
    input: {term: body.text, filter: body.filter}
    rules: {term: {sensitive: true}, filter: {optional: true}}
    output: [title]
    permission: catalog:read
`
	p := &manifest.Project{Kind: "domain", Domain: "catalog", Module: "example.test/catalog"}
	for _, bad := range []string{
		strings.Replace(spec, "sensitive: true", "sensitive: false", 1),
		strings.Replace(spec, "body.filter", "query.filter", 1),
		strings.Replace(spec, "permission: catalog:read", "public: true", 1),
		strings.Replace(spec, "[title]", "[title, term]", 1),
		spec + "    inbox: catalog.item.search.v1\n",
		spec + "    snapshot: {active: bool}\n",
	} {
		if _, err := assembly.Render(p, []byte(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	w := newWorkspace(t)
	d := w.project(t, "catalog", false, false)
	write(t, filepath.Join(d, assembly.APIFile), []byte(spec))
	if err := assembly.Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(d, "internal/catalog/usecase_searchitems.go"), []byte(`package catalog
import ("context";"sync/atomic")
var Reads atomic.Int64
func(s *Service) searchItems(ctx context.Context,in SearchItemsInput)(SearchItemsOutput,error){
 Reads.Add(1)
 if in.Term=="private" && (in.Filter==nil || *in.Filter=="one") {return SearchItemsOutput{Title:"match"},nil}
 return SearchItemsOutput{Title:"missing"},nil
}`))
	write(t, filepath.Join(d, "internal/catalog/usecase_searchitems_test.go"), render(t, "managed_search_test.go.tmpl", nil))
	w.validate(t, d)
}

func TestPublicSearch(t *testing.T) {
	const spec = `version: 1
operations:
  - name: SearchItem
    resource: catalog/v1/items
    action: search
    input: {reference: body.reference, code: body.code}
    rules: {reference: {sensitive: true, max_length: 32}, code: {sensitive: true, max_length: 32}}
    output: [title]
    public: true
`
	p := &manifest.Project{Kind: "domain", Domain: "catalog", Module: "example.test/catalog"}
	for _, pair := range [][2]string{
		{"reference: body.reference", "reference: query.reference"},
		{"body.code", "body.other"},
		{"sensitive: true", "sensitive: false"},
		{"sensitive: true", "optional: true, sensitive: true"},
		{"max_length: 32", "max_length: 513"},
		{"max_length: 32", "max_length: 0"},
		{"[title]", "[code]"},
		{"rules: {", "rules: {title: {items: {}, max_items: 1}, "},
		{"public: true", "public: true\n    permission: catalog:read"},
		{"public: true", "public: true\n    inbox: catalog.item.read.v1"},
	} {
		if _, err := assembly.Render(p, []byte(strings.Replace(spec, pair[0], pair[1], 1))); err == nil {
			t.Fatal(pair)
		}
	}
	if _, err := assembly.Render(p, []byte(strings.ReplaceAll(spec, "reference", "token"))); err == nil {
		t.Fatal("accepted opaque grant")
	}
	w := newWorkspace(t)
	d := w.project(t, "catalog", false, false)
	write(t, filepath.Join(d, assembly.APIFile), []byte(spec))
	if err := assembly.Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(d, "internal/catalog/usecase_searchitem.go"), []byte(`package catalog
import("context";"github.com/forgeplex/appkit/apperr")
func(s *Service)searchItem(ctx context.Context,in SearchItemInput)(SearchItemOutput,error){
 if in.Reference!="private"||in.Code!="second"{return SearchItemOutput{},apperr.PermissionDenied("no match")}
 return SearchItemOutput{Title:"match"},nil
}`))
	write(t, filepath.Join(d, "internal/catalog/usecase_searchitem_test.go"), render(t, "managed_public_search_test.go.tmpl", nil))
	w.validate(t, d)
}
