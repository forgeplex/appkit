package acceptance

import (
	"crypto/sha256"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	appfiles "github.com/forgeplex/appkit/internal/workspace"
)

// TestWriteAndInboxLifecycle checks source generation and dispatch. The
// PostgreSQL delivery tests exercise actual transaction and replay behavior.
func TestWriteAndInboxLifecycle(t *testing.T) {
	for _, repo := range []string{"first", "second"} {
		t.Run(repo, exerciseOperationCycle)
	}
}
func exerciseOperationCycle(t *testing.T) {
	w := newWorkspace(t)
	dir := w.project(t, "catalog", false, true)
	spec := filepath.Join(dir, assembly.APIFile)
	original := read(t, spec)
	snapshot := func() map[string][sha256.Size]byte {
		t.Helper()
		files := map[string][sha256.Size]byte{}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				files[path] = sha256.Sum256(read(t, path))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	w.goOK(t, dir, nil, "mod", "tidy")
	before := snapshot()
	var prior, priorRead string
	for _, step := range []struct{ name, readName, resource, topic string }{
		{"CreateItem", "GetItem", "items", "create"},
		{"CreateItem", "GetItem", "products", "submit"},
		{"SubmitItem", "FindItem", "products", "submit"},
		{},
	} {
		if step.name != prior && prior != "" {
			for _, old := range []string{prior, priorRead} {
				for _, ext := range []string{".go", "_test.go"} {
					if err := os.Remove(filepath.Join(dir, assembly.UseCase{Name: old}.Base("catalog")+ext)); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		if step.name == "" {
			write(t, spec, original)
		} else {
			body := strings.NewReplacer("CreateItem", step.name, "/items", "/"+step.resource, ".create.", "."+step.topic+".", "GetItem", step.readName).Replace(readItem + createItem)
			write(t, spec, []byte(body))
			if prior == "" {
				for _, name := range []string{step.readName, step.name} {
					plan, err := assembly.PlanAdd(t.Context(), dir, name)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := appfiles.Apply(t.Context(), dir, plan); err != nil {
						t.Fatal(err)
					}
				}
			}
			readBase := filepath.Join(dir, assembly.UseCase{Name: step.readName}.Base("catalog"))
			readRepl := strings.NewReplacer("GetItem", step.readName, "getItem", strings.ToLower(step.readName[:1])+step.readName[1:])
			write(t, readBase+".go", []byte(readRepl.Replace(`package catalog
import "context"
func(s *Service)getItem(_ context.Context,in GetItemInput)(GetItemOutput,error){
 return GetItemOutput{ID:in.ID,Title:"title"},nil
}
`)))
			write(t, readBase+"_test.go", []byte(readRepl.Replace(`package catalog
import "testing"
func TestGetItem(t *testing.T){
 out,err:=new(Service).GetItem(t.Context(),GetItemInput{ID:"a"})
 if err!=nil||out.ID!="a"||out.Title!="title"{t.Fatal(out,err)}
}
`)))
			base := filepath.Join(dir, assembly.UseCase{Name: step.name}.Base("catalog"))
			repl := strings.NewReplacer("CreateItem", step.name, "createItem", strings.ToLower(step.name[:1])+step.name[1:])
			write(t, base+".go", []byte(repl.Replace(`package catalog
import "context"
func(*Service) AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}
func createItem(_ context.Context,_ CommandScope,in CreateItemInput)(CreateItemOutput,error){
 return CreateItemOutput{ID:in.ID,Title:in.Title},nil
}
`)))
			write(t, base+"_test.go", []byte(repl.Replace(`package catalog
import("context";"testing")
func TestCreateItem(t *testing.T){
 calls:=0
 svc:=NewService(Dependencies{},nil,func(ctx context.Context,fn func(context.Context,Writes)error)error{calls++;return fn(ctx,nil)})
 out,err:=svc.CreateItem(t.Context(),CreateItemInput{ID:"a",Title:"title",Code:"ok"})
 if err!=nil||calls!=1||out.ID!="a"||out.Title!="title"{t.Fatal(out,err,calls)}
}
`)))
		}
		if err := assembly.Generate(t.Context(), dir, false); err != nil {
			t.Fatal(err)
		}
		if err := assembly.Generate(t.Context(), dir, true); err != nil {
			t.Fatal(err)
		}
		module := string(read(t, filepath.Join(dir, "internal/module/module.go")))
		if step.name != "" {
			for _, key := range []string{"GET /catalog/v1/" + step.resource + "/{id}", "POST /catalog/v1/" + step.resource, "catalog.item." + step.topic + ".v1", "Prepare" + step.name} {
				if !strings.Contains(module, key) {
					t.Fatalf("%s missing %s", step.name, key)
				}
			}
		}
		if step.resource == "products" && (strings.Contains(module, "GET /catalog/v1/items/") || strings.Contains(module, "POST /catalog/v1/items") || strings.Contains(module, "catalog.item.create.v1")) {
			t.Fatal("old route or subscription retained")
		}
		if prior != "" && step.name != prior {
			if strings.Contains(module, "Prepare"+prior) {
				t.Fatal("old Inbox binding retained", prior)
			}
			for _, name := range []string{"internal/catalog/ops.gen.go", "gen/dto/dto.gen.go", "gen/http/ops.gen.go", "gen/inbox/ops.gen.go"} {
				path := filepath.Join(dir, name)
				if step.name == "" {
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatal("obsolete operation file", path, err)
					}
				} else if data := string(read(t, path)); strings.Contains(data, prior) || strings.Contains(data, priorRead) {
					t.Fatal("obsolete operation", path)
				}
			}
		}
		w.goOK(t, dir, nil, "build", "-mod=readonly", "./...")
		w.goOK(t, dir, nil, "test", "-mod=readonly", "-count=1", "./internal/catalog")
		prior, priorRead = step.name, step.readName
	}
	after := snapshot()
	if !maps.Equal(before, after) {
		for path, v := range before {
			if got, ok := after[path]; !ok || got != v {
				t.Errorf("changed or missing file %s", path)
			}
		}
		for path := range after {
			if _, ok := before[path]; !ok {
				t.Errorf("residual file %s", path)
			}
		}
	}
}
