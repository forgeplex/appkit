package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func TestLocalInvalidation(t *testing.T) {
	files := typedFixture(t)
	files[declaration] = typedProject + "settings: true\ntenant: true\n"
	files[APIFile] = strings.Replace(files[APIFile], "inbox: catalog.item.create.v1", "invalidateLocal: true", 1)
	p, err := manifest.ParseV2([]byte(files[declaration]))
	if err != nil {
		t.Fatal(err)
	}
	for before, after := range map[string]string{
		"permission: catalog:create": "public: true",
		"invalidateLocal: true":      "invalidateLocal: true\n    inbox: catalog.item.create.v1",
		"output: [id, title]":        "output: [title]",
		"action: read":               "action: read\n    invalidateLocal: true",
	} {
		if _, err := Render(p, []byte(strings.ReplaceAll(files[APIFile], before, after))); err == nil {
			t.Errorf("accepted %s", after)
		}
	}
	p.Tenant = false
	if _, err := Render(p, []byte(files[APIFile])); err == nil {
		t.Error("missing tenant")
	}
	const logic = "internal/catalog/logic.go"
	files[logic] = strings.Replace(files[logic], "type state struct{}", "type state struct{invalidated []string}", 1) + `
 func(s *Service)invalidateCreateItem(tenant,id string){s.invalidated=append(s.invalidated,tenant+"/"+id)}
 `
	files["internal/catalog/local_test.go"] = `package catalog
 import(
 "context";"errors";"testing"
 "github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx"
 )
 func TestLocal(t *testing.T){
 ctx:=callctx.With(t.Context(),callctx.Meta{TenantID:"a"})
 svc:=&Service{}
 attempts:=0
 svc.BindWrites(func(tc context.Context,fn func(context.Context,Writes)error)error{
 attempts++
 if err:=fn(tc,nil);err!=nil{return err}
 if len(svc.invalidated)!=0{t.Fatal("invalidation inside transaction")}
 if attempts==1{return errors.New("commit failed")}
 return nil
 })
 in:=CreateItemInput{ID:"item",Title:"value",Code:"code"}
 for _,bad:=range []context.Context{t.Context(),tx.With(ctx,1),tx.WithReadAllTenants(ctx)}{
 if _,err:=svc.CreateItem(bad,in);err==nil||attempts!=0{t.Fatal("invalid transaction accepted")}
 }
 if out,err:=svc.CreateItem(ctx,in);err==nil||out.ID!=""||len(svc.invalidated)!=0{t.Fatal("invalidated after failed commit")}
 if _,err:=svc.CreateItem(ctx,in);err!=nil||len(svc.invalidated)!=1||svc.invalidated[0]!="a/item"||attempts!=2{t.Fatal(err,svc.invalidated)}
 }`
	dir := t.TempDir()
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/catalog")
}
