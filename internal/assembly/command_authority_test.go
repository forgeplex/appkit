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
		"code: query.code", "code: query.code, note: body.note, labels: body.labels",
		"inbox: catalog.item.create.v1", "rules: {note: {optional: true}, labels: {optional: true, string_map_bytes: 12}}",
	).Replace(files[APIFile])
	files["internal/catalog/logic.go"] = strings.NewReplacer(
		"AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}", `AuthorizeCreateItem(_ context.Context,in CreateItemInput)error{
 if in.Note==nil || *in.Note!="original"{return context.DeadlineExceeded}
 *in.Note="changed"
 if in.Labels["k"]!="v"{return context.DeadlineExceeded}
 in.Labels["k"]="changed"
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
 in:=CreateItemInput{ID:"1",Title:"test",Code:"deny",Note:&note,Labels:map[string]string{"k":"v"}}
 if _,err:=svc.CreateItem(t.Context(),in);err!=context.Canceled||started!=0||in.Labels["k"]!="v"||note!="original"{t.Fatal(err,started,note)}
 in.Code="allow"
 if out,err:=svc.CreateItem(t.Context(),in);err!=nil||started!=1||in.Labels["k"]!="v"||note!="original"||out.Title!="original"{t.Fatal(out,err,started,note)}
 }`
	for path, data := range files {
		write(t, dir, path, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/catalog")
}

func TestInboxCommandAuthorization(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	delete(files, "catalog_test.go")
	files["internal/catalog/logic.go"] = strings.Replace(files["internal/catalog/logic.go"], "AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}", `AuthorizeCreateItem(_ context.Context,in CreateItemInput)error{if in.Code=="deny"{return context.Canceled};return nil}`, 1)
	files["internal/catalog/inbox_test.go"] = `package catalog
 import("context";"testing";"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/tx";"github.com/forgeplex/appkit/callctx")
 func TestPrepared(t *testing.T){
 svc:=new(Service)
 calls:=0
 svc.BindWrites(func(ctx context.Context,fn func(context.Context,Writes)error)error{calls++;return fn(ctx,nil)})
 ctx:=appkit.WithActor(t.Context(),appkit.Actor{UserID:"owner",Perms:[]string{"create"}})
 in:=CreateItemInput{ID:"1",Title:"test",Code:"deny"}
 if _,err:=svc.CreateItem(ctx,in);err!=context.Canceled||calls!=0{t.Fatal(err,calls)}
 evt:=appkit.Event{ID:"e",Topic:"catalog.item.create.v1"}
 if _,err:=svc.PrepareCreateItemDelivery(ctx,evt.ID,in);err!=context.Canceled||calls!=0{t.Fatal(err,calls)}
 in.Code="ok"
 run,err:=svc.PrepareCreateItemDelivery(ctx,evt.ID,in)
 if err!=nil{t.Fatal(err)}
 tc:=tx.With(ctx,1)
 for _,wrong:=range []context.Context{
 appkit.WithActor(tc,appkit.Actor{UserID:"other"}),
 callctx.With(tc,callctx.Meta{TenantID:"other"}),
 tx.WithReadAllTenants(tc),
 appkit.WithServicePrincipal(tc,appkit.ServicePrincipal{Subject:"other"}),
 }{if err:=run(wrong,evt);err==nil||calls!=0{t.Fatal("changed identity accepted")}}
 other:=evt;other.ID="other"
 if err:=run(tc,other);err==nil||calls!=0{t.Fatal("changed event accepted")}
 if err:=run(tc,evt);err!=nil||calls!=1{t.Fatal(err,calls)}
 if err:=run(tc,evt);err==nil||calls!=1{t.Fatal("prepared twice")}
 }`
	for path, data := range files {
		write(t, dir, path, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/catalog")
}
