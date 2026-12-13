package archcheck

import (
	"github.com/forgeplex/appkit/internal/assembly"
	"os"
	"path/filepath"
	"testing"
)

func TestUseCaseOwnership(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "internal/catalog")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	ops := []assembly.UseCase{{Name: "GetItem"}, {Name: "CreateItem", Write: true}}
	put := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte("package catalog\n"+body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(n int) {
		t.Helper()
		if issues := checkUseCases(dir, "catalog", ops); len(issues) != n {
			t.Fatalf("expected %d findings, got %v", n, issues)
		}
	}
	check(4)
	put("usecase_getitem.go", "func(s *Service)GetItem(){return}\nfunc createItem(){return}")
	put("usecase_getitem_test.go", "func TestGetItem(t *testing.T){if !ok{t.Fatal(err)}}")
	check(2)
	put("usecase_createitem.go", "func (s *Service) createItem(){return}")
	put("usecase_createitem_test.go", "func TestCreateItem(t *testing.T){ t.Skip() }")
	check(2)
	put("usecase_getitem.go", "func(s *Service)GetItem(){return}")
	put("usecase_createitem.go", "func createItem(){return}")
	check(1)
	put("usecase_createitem_test.go", "func TestCreateItem(t *testing.T){if !ok{t.Errorf(\"failure\")}}")
	check(0)
	put("usecase_retired.go", "func retired(){}")
	check(1)
	put("usecase_getitem_test.go", `func TestGetItem(t *testing.T){t.Fatal("replace with a business assertion")}`)
	check(2)
}
