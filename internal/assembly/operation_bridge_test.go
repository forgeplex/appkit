package assembly

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOperationService(t *testing.T) {
	for _, typed := range []bool{false, true} {
		name := "plain"
		if typed {
			name = "typed"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			f := typedFixture(t)
			const provides = `  - path: example.org/catalog/contract/api
    provides: [{type: Service}, {type: Service, name: reporting}]
`
			if typed {
				// A command with an explicit empty input still has a domain Input,
				// while its SDK method only takes context.Context.
				const emptyInput = `  - name: StartExport
    resource: catalog/v1/exports
    action: create
    input: {}
    output: [id]
    permission: catalog:export
`
				f[APIFile] = strings.Replace(f[APIFile], writeOp, writeOp+emptyInput, 1)
				f["internal/catalog/logic.go"] += `
 func(*Service)AuthorizeStartExport(context.Context,StartExportInput)error{return nil}
 func startExport(context.Context,CommandScope,StartExportInput)(StartExportOutput,error){return StartExportOutput{ID:"export"},nil}
`
				f[declaration] = strings.Replace(f[declaration], "packages:\n", "packages:\n"+provides, 1)
			} else {
				f = map[string]string{
					declaration: strings.Replace(project, "postgres: true", "postgres: false", 1) + "packages:\n" + provides,
					APIFile:     ops + strings.Replace(readOp, "permission: catalog:read", "public: true", 1),
					"go.mod":    f["go.mod"],
					"internal/catalog/logic.go": `package catalog
import "context"
func(*Service)getItem(_ context.Context,in GetItemInput)(GetItemOutput,error){return GetItemOutput{in.ID,"read"},nil}
`,
				}
			}
			f["bridge_test.go"] = `package catalog
import(
 "context"
 "testing"
 "github.com/forgeplex/appkit"
 "github.com/forgeplex/appkit/tx"
 "example.org/catalog/contract/api"
 %POOL_IMPORT%
)
func TestBridge(t *testing.T){
 consumer:=appkit.ModuleFunc("consumer",func(r *appkit.Registry) error{
  r.Setup(func(ctx context.Context)error{
   local,err:=appkit.Resolve[api.Service](r)
   if err!=nil{return err}
   named,err:=appkit.ResolveNamed[api.Service](r,"reporting")
   if err!=nil{return err}
   for _,svc:=range []api.Service{local,named}{
    req:=api.GetItemRequest{ID:"item1"}
    got,err:=svc.GetItem(ctx,req)
    if err!=nil||got.ID!=req.ID||got.Title!="read"{t.Fatalf("wrong result: %+v %v",got,err)}
    if out,err:=svc.GetItem(tx.With(ctx,struct{}{}),req);err==nil||out.ID!=""{t.Fatal("transaction crossed boundary")}
   }
   return nil
  })
  return nil
 })
 app:=appkit.New([]appkit.Module{Module(Options{%POOL%}),consumer},appkit.SkipMigrations(),appkit.Security(appkit.SecurityMixed),appkit.ExposeOperations(appkit.OperationBinding{Operation:"catalog.GetItem",Audience:"public"}))
 if err:=app.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
}
`
			imp, pool := "", ""
			if typed {
				imp, pool = `"github.com/jackc/pgx/v5/pgxpool"`, "Pool:new(pgxpool.Pool)"
			}
			f["bridge_test.go"] = strings.NewReplacer("%POOL_IMPORT%", imp, "%POOL%", pool).Replace(f["bridge_test.go"])
			for n, s := range f {
				write(t, dir, n, []byte(s))
			}
			for _, check := range []bool{false, true} {
				if err := Generate(t.Context(), dir, check); err != nil {
					t.Fatal(err)
				}
			}
			run(t, dir, "test", "-mod=mod", "./...")
			mod := filepath.Join(dir, "internal/module/module.go")
			check := func(want bool) {
				b, err := os.ReadFile(mod)
				if err != nil || strings.Contains(string(b), "type operationService struct") != want || strings.Contains(string(b), "ProvideApiService") {
					t.Fatal("contract binding", err)
				}
			}
			check(true)
			write(t, dir, declaration, []byte(strings.Replace(f[declaration], "packages:\n"+provides, map[bool]string{true: "packages:\n"}[typed], 1)))
			if err := Generate(t.Context(), dir, false); err != nil {
				t.Fatal(err)
			}
			check(false)
		})
	}
}
