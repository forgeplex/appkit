package acceptance

import (
	"github.com/forgeplex/appkit/internal/assembly"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratedPages(t *testing.T) {
	w := newWorkspace(t)
	dir := w.project(t, "catalog", false, false)
	declare(t, dir, func(data string) string { return data + "\nexposure:\n  catalog.ListItems: {audience: user}\n" })
	const source = `version: 1
operations:
  - name: ListItems
    resource: catalog/v1/items
    action: list
    permission: catalog:read
    input: {filter: query.state}
    output: [id, outcome]
    rules: {filter: {optional: true, enum: [accepted]}, outcome: {optional: true}}
  - name: ReportItems
    resource: catalog/v1/items
    action: report
    permission: catalog:read
    input: {filter: query.state}
    output: [id, outcome]
    rules: {filter: {optional: true, enum: [accepted]}, outcome: {optional: true}}
`
	write(t, filepath.Join(dir, assembly.APIFile), []byte(source))
	for _, name := range []string{"ListItems", "ReportItems"} {
		method := strings.ToLower(name[:1]) + name[1:]
		extra := "NextCursor:in.Cursor"
		if name == "ReportItems" {
			extra = "Total:in.Page"
		}
		base := filepath.Join(dir, "internal/catalog/usecase_"+strings.ToLower(name))
		write(t, base+".go", []byte(strings.NewReplacer("NAME", name, "METHOD", method, "EXTRA", extra).Replace(`package catalog
import "context"
func(s *Service)METHOD(ctx context.Context,in NAMEInput)(NAMEOutput,error){
 return NAMEOutput{Items:[]NAMERow{{ID:in.Limit,Outcome:in.Filter}},EXTRA},nil
}`)))
		write(t, base+"_test.go", []byte(strings.ReplaceAll(`package catalog
import "testing"
func TestNAME(t *testing.T){
 if _,err:=new(Service).NAME(t.Context(),NAMEInput{Limit:"201"});err==nil{t.Fatal("limit")}
}`, "NAME", name)))
	}
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "internal/http/pages_test.go"), render(t, "pages_test.go.tmpl", nil))
	w.link(t, dir, "catalog/contract", filepath.Join(dir, "contract"))
	w.validate(t, dir)
}
