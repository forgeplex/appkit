package assembly

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestLifecycleEdit(t *testing.T) {
	d := t.TempDir()
	const base = "internal/catalog/aggregate/item/"
	write(t, d, declaration, []byte(project))
	write(t, d, APIFile, []byte(empty))
	write(t, d, base+"aggregate.go", []byte(`package item
 type Aggregate interface{sealed();Finish(bool)bool}
 type item struct{state lifecycle}
 func(*item)sealed(){}
 func New()(Aggregate,error){return &item{initialLifecycle()},nil}
 func Restore()(Aggregate,error){return New()}
 type guardFacts struct{paid bool}
 func guardPaid(f guardFacts)bool{return f.paid}
 func(i *item)Finish(paid bool)bool{return i.state.applyFinish(guardFacts{paid})}
 `))
	write(t, d, base+"state.yaml", []byte(`axes:
 - {name: Order, initial: Open, codes: [Open, Done], terminal: [Done]}
 - {name: Shipment, initial: Held, codes: [Held, Sent], terminal: [Sent]}
steps:
 - {action: Finish, guard: Paid, from: [Open, Held], to: [Done, Sent]}
`))
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), d, check); err != nil {
			t.Fatal(err)
		}
	}
	write(t, d, base+"state_test.go", []byte(`package item
 import "testing"
 func TestFinish(t *testing.T){
 if _,ok:=restoreLifecycle("Order=Done/Shipment=Held");ok{t.Fatal("unreachable tuple")}
 v,ok:=restoreLifecycle("Order=Done/Shipment=Sent")
 if !ok||v.applyFinish(guardFacts{true}){t.Fatal("terminal restore")}
 x,_:=New()
 if x.Finish(false)||!x.Finish(true)||x.Finish(true){t.Fatal("invalid guard or transition")}
 }
 `))
	cmd := exec.Command("go", "test", "aggregate.go", "lifecycle.gen.go", "lifecycle.gen_test.go", "state_test.go")
	cmd.Dir = filepath.Join(d, base)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	if err := os.Remove(filepath.Join(d, base, "state.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"lifecycle.gen.go", "lifecycle.gen_test.go", "lifecycle.gen.md"} {
		if _, err := os.Stat(filepath.Join(d, base, file)); !os.IsNotExist(err) {
			t.Fatal(file, err)
		}
	}
}
