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
