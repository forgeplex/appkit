package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
)

func TestCompositionQuery(t *testing.T) {
	w := newWorkspace(t)
	d := w.project(t, "shop", true, false)
	input := filepath.Join(d, assembly.APIFile)
	write(t, input, []byte(strings.ReplaceAll(readItem, "catalog", "shop")))
	if err := assembly.Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	impl := filepath.Join(d, "internal/shop/usecase_getitem.go")
	test := filepath.Join(d, "internal/shop/usecase_getitem_test.go")
	write(t, impl, []byte(`package shop
import "context"
func(s *Service)getItem(_ context.Context,in GetItemInput)(GetItemOutput,error){
 title:="item"
 got:=s.deps.DeclaredPermissions
 if len(got)==2&&got[0].Code=="extra:see"&&got[0].Challenge&&got[1].Code=="shop:read"{
  title=got[0].Name
 }
 return GetItemOutput{ID:in.ID,Title:title},nil
}`))
	write(t, test, []byte(`package shop
import "testing"
func TestGetItem(t *testing.T){
 got,err:=new(Service).GetItem(t.Context(),GetItemInput{ID:"key"})
 if err!=nil||got.ID!="key"{t.Fatal(got,err)}
}`))
	catalogTest := filepath.Join(d, "cmd/shop/catalog_test.go")
	write(t, catalogTest, []byte(`package main
import (
 "context"
 "testing"
 "github.com/forgeplex/appkit"
 "example.test/shop/internal/shop"
 "example.test/shop/internal/module"
)
func TestCompositionCatalog(t *testing.T) {
 for _,reverse:=range []bool{false,true}{
 var svc *shop.Service
 extra:=appkit.ModuleFunc("extra",func(r *appkit.Registry)error{
  r.Permissions(appkit.PermissionDecl{Code:"extra:see",Name:"See",Challenge:true})
  r.Setup(func(context.Context)error{
   svc=appkit.MustResolve[*shop.Service](r)
   return nil
  })
  return nil
 })
 mods:=[]appkit.Module{module.New(module.Options{},nil),extra}
 if reverse{mods[0],mods[1]=mods[1],mods[0]}
 app:=appkit.New(mods,appkit.Security(appkit.SecurityUserFacing),
  appkit.ExposeOperations(appkit.OperationBinding{Operation:"shop.GetItem",Audience:"user"}))
 if err:=app.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
 if svc==nil{t.Fatal("composition not resolved")}
 ctx:=appkit.WithActor(t.Context(),appkit.Actor{UserID:"u",Perms:[]string{"shop:read"}})
 got,err:=svc.GetItem(ctx,shop.GetItemInput{ID:"key"})
 if err!=nil||got.Title!="See"{t.Fatal(got,err)}
 }
}
`))
	w.validate(t, d)
	if err := os.Remove(catalogTest); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(test); err != nil {
		t.Fatal(err)
	}
	vs, err := archcheck.Run(d)
	if err != nil || len(vs) != 1 || vs[0].RuleID != archcheck.UseCases {
		t.Fatalf("missing test: %v %v", vs, err)
	}
	write(t, input, []byte(strings.ReplaceAll(readItem+createItem, "catalog", "shop")))
	if _, err := assembly.Plan(t.Context(), d); err == nil {
		t.Fatal("accepted system database write")
	}
	if err := os.Remove(impl); err != nil {
		t.Fatal(err)
	}
	write(t, input, []byte("version: 1\noperations: []\n"))
	if err := assembly.Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	w.validate(t, d)
}
