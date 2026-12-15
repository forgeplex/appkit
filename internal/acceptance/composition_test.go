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
func(s *Service)getItem(_ context.Context,in GetItemInput)(GetItemOutput,error){return GetItemOutput{ID:in.ID,Title:"item"},nil}`))
	write(t, test, []byte(`package shop
import "testing"
func TestGetItem(t *testing.T){
 got,err:=new(Service).GetItem(t.Context(),GetItemInput{ID:"key"})
 if err!=nil||got.ID!="key"{t.Fatal(got,err)}
}`))
	w.validate(t, d)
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
