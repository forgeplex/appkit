package assembly

import (
	"strings"
	"testing"
)

func TestOrdinaryCommandAuthorizesBeforeWrites(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	delete(files, "catalog_test.go")
	files[APIFile] = strings.NewReplacer(
		"code: query.code", "code: query.code, note: body.note",
		"inbox: catalog.item.create.v1", "rules: {note: {optional: true}}",
	).Replace(files[APIFile])
	files["internal/catalog/logic.go"] = strings.NewReplacer(
		"AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}", `AuthorizeCreateItem(_ context.Context,in CreateItemInput)error{
 if in.Note==nil || *in.Note!="original"{return context.DeadlineExceeded}
 *in.Note="changed"
 if in.Code=="deny"{return context.Canceled}
 return nil
 }`,
		"return CreateItemOutput{in.ID,in.Title},nil", "return CreateItemOutput{in.ID,*in.Note},nil",
	).Replace(files["internal/catalog/logic.go"])
	files["internal/catalog/authority_test.go"] = `package catalog
 import("testing";"context")
 func TestDirectCommand(t *testing.T){
 svc:=new(Service)
 started:=0
 svc.BindWrites(func(ctx context.Context,fn func(context.Context,Writes)error)error{
 started++
 return fn(ctx,nil)
 })
 note:="original"
 in:=CreateItemInput{ID:"1",Title:"test",Code:"deny",Note:&note}
 if _,err:=svc.CreateItem(t.Context(),in);err!=context.Canceled||started!=0||note!="original"{t.Fatal(err,started,note)}
 in.Code="allow"
 if out,err:=svc.CreateItem(t.Context(),in);err!=nil||started!=1||note!="original"||out.Title!="original"{t.Fatal(out,err,started,note)}
 }`
	for path, data := range files {
		write(t, dir, path, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/catalog")
}
