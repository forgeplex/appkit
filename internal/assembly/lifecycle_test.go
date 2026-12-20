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
 func(i *item)Finish(paid bool)bool{_,ok:=i.state.applyFinish(guardFacts{paid});return ok}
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
	adapter := filepath.Join(d, "internal/postgres/lifecycle_item.gen.go")
	if _, err := os.Stat(adapter); err != nil {
		t.Fatal(err)
	}
	write(t, d, base+"state_test.go", []byte(`package item
 import "testing"
 func TestFinish(t *testing.T){
 if _,ok:=restoreLifecycle("Order=Done/Shipment=Held");ok{t.Fatal("unreachable tuple")}
 v,ok:=restoreLifecycle("Order=Done/Shipment=Sent")
 if _,applied:=v.applyFinish(guardFacts{true});!ok||applied{t.Fatal("terminal restore")}
 fresh:=initialLifecycle()
 change,applied:=fresh.applyFinish(guardFacts{true})
 if !applied||change!=(Transition{"Finish","Order=Open/Shipment=Held","Order=Done/Shipment=Sent"}){t.Fatal(change)}
 x,_:=New()
 if x.Finish(false)||!x.Finish(true)||x.Finish(true){t.Fatal("invalid guard or transition")}
 }
 `))
	cmd := exec.Command("go", "test", "aggregate.go", "lifecycle.gen.go", "lifecycle.gen_test.go", "state_test.go")
	cmd.Dir = filepath.Join(d, base)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	consumer := t.TempDir()
	write(t, consumer, "go.mod", []byte("module example.org/catalog\ngo 1.27.4\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => "+root+"\n"))
	for _, file := range []string{base + "aggregate.go", base + "lifecycle.gen.go", "internal/postgres/lifecycle_item.gen.go"} {
		data, err := os.ReadFile(filepath.Join(d, file))
		if err != nil {
			t.Fatal(err)
		}
		write(t, consumer, file, data)
	}
	write(t, consumer, "internal/postgres/writer.go", []byte(`package postgres
 import "github.com/forgeplex/appkit/pgtx"
 type Writer struct{db *pgtx.Writer}
 `))
	cmd = exec.Command("go", "test", "-mod=mod", "./internal/postgres")
	cmd.Dir = consumer
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	if err := os.Remove(filepath.Join(d, base, "state.yaml")); err != nil {
		t.Fatal(err)
	}
	retired := driftIssues(t, d)
	for _, name := range []string{base + "lifecycle.gen.go", base + "lifecycle.gen_test.go", base + "lifecycle.gen.md", "internal/postgres/lifecycle_item.gen.go"} {
		if issue := retired[name]; issue.Kind != "retired" || issue.Source != base+"state.yaml" {
			t.Fatalf("unexpected retirement: %+v", issue)
		}
	}
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(adapter); !os.IsNotExist(err) {
		t.Fatal("stale adapter", err)
	}
	for _, file := range []string{"lifecycle.gen.go", "lifecycle.gen_test.go", "lifecycle.gen.md"} {
		if _, err := os.Stat(filepath.Join(d, base, file)); !os.IsNotExist(err) {
			t.Fatal(file, err)
		}
	}

	write(t, d, base+"state.yaml", []byte(`axes: [{name: Order, initial: Open, codes: [Open, Done]}]
steps: [{action: Finish, guard: Paid, from: [Open], to: [Done]}]
`))
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(d, base)); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(adapter); !os.IsNotExist(err) {
		t.Fatal("removed aggregate left adapter", err)
	}
}
