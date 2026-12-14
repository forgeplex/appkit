package assembly

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestAggregateSurface(t *testing.T) {
	const valid = `package item
 type Aggregate interface{sealed(); Rename(string) error}
 type entity struct{name string}
 func(*entity)sealed(){}
 func(e *entity)Rename(n string)error{e.name=n;return nil}
 func New(n string)(Aggregate,error){return &entity{n},nil}
 func Restore(n string)(Aggregate,error){return New(n)}`
	for _, extra := range []string{"", "type Public = entity", "type other struct{entity}", "func Create(){}", "var Shared Aggregate", "type exposed struct{Value int}"} {
		f, err := parser.ParseFile(token.NewFileSet(), "aggregate.go", valid+"\n"+extra, 0)
		if err != nil {
			t.Fatal(err)
		}
		rejected := false
		inspectAggregate("internal/catalog/aggregate/item/aggregate.go", "catalog", f, func(ast.Node, string) { rejected = true })
		if rejected != (extra != "") {
			t.Errorf("rejected=%v for %q", rejected, extra)
		}
	}
}
func TestLifecycleWrites(t *testing.T) {
	for _, line := range []string{"i.state.applyFinish(f)", "i.state=other", "i.state.stateOrder=code0_1", "_=&i.state", "_=Transition{}", "_=lifecycle{}"} {
		f, err := parser.ParseFile(token.NewFileSet(), "aggregate.go", "package item; func change(){"+line+"}", 0)
		if err != nil {
			t.Fatal(err)
		}
		rejected := false
		inspectLifecycle(f, func(ast.Node, string) { rejected = true })
		if rejected != (line != "i.state.applyFinish(f)") {
			t.Errorf("rejected=%v for %s", rejected, line)
		}
	}
}
