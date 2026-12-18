package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func TestSingleDeliveryCommand(t *testing.T) {
	files := typedFixture(t)
	files[declaration] = typedProject + "settings: true\ntenant: true\n"
	const spec = `confirmation: approve_item
    rules:
      command_id: {format: uuid}
      receipt: {sensitive: true, max_length: 256}`
	command := strings.NewReplacer("inbox: catalog.item.create.v1", spec, "input: {id:", "input: {command_id: body.command_id, id:", "output: [id, title]", "output: [id, receipt]").Replace(writeOp)
	api := strings.Replace(files[APIFile], writeOp, command, 1)
	files[APIFile] = api
	p, err := manifest.ParseV2([]byte(files[declaration]))
	if err != nil {
		t.Fatal(err)
	}
	batch, err := manifest.ParseV2([]byte(batchProject))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(batch, []byte(strings.Replace(api, spec, batchDeclaration+"\n    "+spec, 1))); err == nil {
		t.Fatal("accepted batch sensitive output")
	}
	platform, err := manifest.ParseV2([]byte(sharedProject))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(platform, []byte(strings.Replace(api, spec, "scope: platform\n    "+spec, 1))); err == nil {
		t.Fatal("accepted platform sensitive output")
	}
	for _, change := range [][2]string{
		{"confirmation: approve_item", ""},
		{"format: uuid", "format: uuid, optional: true"},
		{"body.command_id", "body.reference"},
		{", max_length: 256", ""},
		{"max_length: 256", "max_length: 65537"},
		{"[id, receipt]", "[string, receipt]"},
		{"body.title", "body.receipt, receipt: body.extra"},
	} {
		if _, err := Render(p, []byte(strings.Replace(api, change[0], change[1], 1))); err == nil {
			t.Errorf("accepted %q", change)
		}
	}
	generated, err := Render(p, []byte(api))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(generated["internal/module/module.go"]), "idem.SingleDeliveryOperation(") {
		t.Fatal("missing single delivery")
	}
	files["internal/catalog/output_test.go"] = `package catalog
 import("fmt";"testing";"log/slog")
 func TestOutput(t *testing.T){
 v:=CreateItemOutput{ID:"id",Receipt:"first-only"}
 if fmt.Sprint(v)!="[REDACTED]"||fmt.Sprintf("%#v",v)!="[REDACTED]"||slog.AnyValue(v).Resolve().String()!="[REDACTED]"{t.Fatal("receipt disclosed")}
 }`
	dir := t.TempDir()
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/catalog", "./internal/module")
}
