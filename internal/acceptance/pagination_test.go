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
  - name: GetItem
    resource: catalog/v1/items
    action: read
    permission: catalog:read
    input: {id: path.id}
    output: [id, detail]
    rules: {detail: {optional: true, fields: {code: {enum: [ok]}}}}
  - name: ListItems
    resource: catalog/v1/items
    action: list
    permission: catalog:read
    input: {filter: query.state}
    output: [id, outcome, detail]
    rules: {filter: {optional: true, enum: [accepted]}, detail: {optional: true, fields: {code: {enum: [ok]}}}, outcome: {optional: true}}
  - name: ReportItems
    resource: catalog/v1/items
    action: report
    summary: {count: {format: integer, min: "0"}, buckets: {string_map_bytes: 256}}
    permission: catalog:read
    input: {filter: query.state}
    output: [id, outcome, detail, summary]
    rules: {summary: {enum: [row]}, filter: {optional: true, enum: [accepted]}, detail: {optional: true, fields: {code: {enum: [ok]}}}, outcome: {optional: true}}
`
	write(t, filepath.Join(dir, assembly.APIFile), []byte(source))
	write(t, filepath.Join(dir, "internal/catalog/usecase_getitem.go"), []byte(`package catalog
import "context"
func(s *Service)getItem(_ context.Context,in GetItemInput)(GetItemOutput,error){
 out:=GetItemOutput{ID:in.ID}
 if in.ID!="missing"{out.Detail=&struct{Code string "json:\"code\" validate:\"oneof=ok\""}{Code:in.ID}}
 return out,nil
}`))
	write(t, filepath.Join(dir, "internal/catalog/usecase_getitem_test.go"), []byte(`package catalog
import "testing"
func TestGetItem(t *testing.T){
 if out,err:=new(Service).GetItem(t.Context(),GetItemInput{ID:"bad"});err==nil||out.ID!=""||out.Detail!=nil{t.Fatal("invalid output")}
}`))
	for _, name := range []string{"ListItems", "ReportItems"} {
		method := strings.ToLower(name[:1]) + name[1:]
		extra, summary := "NextCursor:in.Cursor", ""
		if name == "ReportItems" {
			extra = "Total:in.Page"
			summary = `out.Items[0].Summary="row"
 out.Summary.Count="8"
 out.Summary.Buckets=map[string]string{"ready":"5"}
 if in.Page=="9"{out.Items=out.Items[:0];out.Total="8"}
 if in.Page=="10"{out.Summary.Count="-1"}`
		}
		base := filepath.Join(dir, "internal/catalog/usecase_"+strings.ToLower(name))
		write(t, base+".go", []byte(strings.NewReplacer("NAME", name, "METHOD", method, "EXTRA", extra, "SUMMARY", summary).Replace(`package catalog
import "context"
func(s *Service)METHOD(ctx context.Context,in NAMEInput)(NAMEOutput,error){
 row:=NAMERow{ID:in.Limit,Outcome:in.Filter}
 if in.Filter!=nil{row.Detail=&struct{Code string "json:\"code\" validate:\"oneof=ok\""}{Code:"ok"}}
 out:=NAMEOutput{Items:[]NAMERow{row},EXTRA}
 SUMMARY
 return out,nil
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
	write(t, filepath.Join(dir, "gen/http/pages_test.go"), render(t, "pages_test.go.tmpl", nil))
	w.link(t, dir, "catalog/contract", filepath.Join(dir, "contract"))
	w.validate(t, dir)
}
