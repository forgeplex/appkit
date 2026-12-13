package acceptance

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
)

func TestManagedContractAssembly(t *testing.T) {
	if testing.Short() {
		t.Skip("build target-specific generated contracts")
	}
	w := newWorkspace(t)
	w.generateContract(t, contractShape{})
	// No Service symbol exists in this approved type-only package.
	write(t, filepath.Join(w.contracts, "labels", "labels.go"), []byte("package labels\ntype Label string\n"))
	const packages = `  - path: example.test/contracts/labels
  - path: example.test/contracts/sample
`
	const consumer = `    consumes:
      - {type: Service, name: primary, field: Echo}
      - {type: Service, name: standby, field: Standby, optional: true}
`
	const remote = `    remotes:
      - {type: Service, name: primary, config: west}
`
	const provider = `    provides:
      - {type: Service, name: primary}
`
	project := func(name, bindings string) string {
		t.Helper()
		dir := w.project(t, name, name == "shop", false)
		w.link(t, dir, "contracts", w.contracts)
		declare(t, dir, func(data string) string {
			data = strings.Replace(data, `contracts: ""`, "contracts: example.test/contracts", 1)
			return strings.Replace(data, "packages: []", "packages:\n"+packages+bindings, 1)
		})
		if strings.Contains(bindings, "remotes:") {
			write(t, filepath.Join(dir, "internal/remote/provider.go"), render(t, "managed_provider.go.tmpl", nil))
		}
		return dir
	}
	bravo := project("bravo", provider)
	write(t, filepath.Join(bravo, "internal/bravo/echo_service.go"), []byte(`package bravo
import ("context";"example.test/contracts/sample"; "example.test/contracts/labels")
func(s *Service) Echo(ctx context.Context, req sample.EchoRequest)(sample.EchoReply,error){
 _,deadline:=ctx.Deadline()
 return sample.EchoReply{Message:string(labels.Label(req.Payload)),HasDeadline:deadline},nil
}
`))
	write(t, filepath.Join(bravo, "contract_test.go"), render(t, "managed_conform_test.go.tmpl", nil))
	catalog := project("catalog", consumer+remote)
	write(t, filepath.Join(catalog, assembly.APIFile), []byte(readItem))
	write(t, filepath.Join(catalog, "internal/catalog/usecase_getitem.go"), []byte(`package catalog
import ("context";"example.test/contracts/sample";"github.com/forgeplex/appkit/apperr")
func(s *Service)getItem(ctx context.Context,in GetItemInput)(GetItemOutput,error){
 v,err:=s.deps.Echo.Echo(ctx,sample.EchoRequest{Payload:in.ID})
 if err!=nil{return GetItemOutput{},err}
 if !v.HasDeadline || s.deps.Standby!=nil{return GetItemOutput{},apperr.New("WRONG_BINDING",500,"binding")}
 return GetItemOutput{ID:v.Message,Title:"wrapped"},nil
}
`))
	write(t, filepath.Join(catalog, "internal/catalog/usecase_getitem_test.go"), []byte(`package catalog
import("testing";"context";"example.test/contracts/sample")
type echo struct{sample.Service}
func(echo)Echo(ctx context.Context,in sample.EchoRequest)(sample.EchoReply,error){
return sample.EchoReply{Message:in.Payload,HasDeadline:true},nil
}
func TestGetItem(t *testing.T){
 out,err:=NewService(Dependencies{Echo:echo{}}).GetItem(t.Context(),GetItemInput{ID:"sample"})
 if err!=nil||out.ID!="sample"{t.Fatalf("reply %v: %v",out,err)}
}
`))
	if err := assembly.Generate(t.Context(), catalog, false); err != nil {
		t.Fatal(err)
	}
	system := project("shop", remote)
	write(t, filepath.Join(system, assembly.APIFile), []byte(strings.ReplaceAll(readItem, "catalog", "shop")))
	for _, file := range []string{"usecase_getitem.go", "usecase_getitem_test.go"} {
		src := read(t, filepath.Join(catalog, "internal/catalog", file))
		write(t, filepath.Join(system, "internal/shop", file), []byte(strings.Replace(string(src), "package catalog", "package shop", 1)))
	}
	w.link(t, system, "bravo", bravo)
	w.link(t, system, "catalog", catalog)
	declare(t, system, func(data string) string {
		data = strings.Replace(data, remote, consumer+remote, 1)
		return strings.Replace(data, "modules: []", "modules: [{path: example.test/catalog}, {path: example.test/bravo}]", 1)
	})
	write(t, filepath.Join(system, "cmd/shop/assembly_test.go"), render(t, "managed_bindings_test.go.tmpl", nil))
	for _, d := range []string{bravo, catalog, system} {
		w.validate(t, d)
	}
}
