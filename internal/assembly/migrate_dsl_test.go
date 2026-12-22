package assembly

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/workspace"
)

func TestDomainMigration(t *testing.T) {
	dir := packageProject(t)
	write(t, dir, declaration, []byte(strings.Replace(project, "postgres: true", "postgres: false", 1)))
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/catalog\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", root)))
	legacy := []byte("version: 1\noperations:\n" + readOp)
	write(t, dir, APIFile, legacy)
	plan, err := PlanAdd(t.Context(), dir, "GetItem")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = workspace.Apply(t.Context(), dir, plan); err != nil {
		t.Fatal(err)
	}
	candidate := `syntax = "v2"
domain catalog
permission read "读取"
type Key struct { ID string }
type Item struct { ID string Title string }

type Service interface { @permission(read)
    @query GetItem(Key) (Item, error)
}
`
	preview := func(s string) (Migration, error) { return PlanDomainMigration(t.Context(), dir, []byte(s)) }
	if _, err := preview(candidate); err == nil || !strings.Contains(err.Error(), "AuthorizeGetItem") {
		t.Fatalf("missing object check: %v", err)
	}
	const impl = "internal/catalog/usecase_getitem.go"
	src, _, err := required(dir, impl)
	if err != nil {
		t.Fatal(err)
	}
	src = append(src, []byte("\nfunc(s *Service) AuthorizeGetItem(ctx context.Context, in GetItemInput) error{return errors.New(\"denied\")}\n")...)
	write(t, dir, impl, src)
	for _, pair := range [][2]string{{"Title string", "Private string"}, {"permission(read)", "permission(admin)"}, {"GetItem(", "ListItems("}, {`"读取"`, `"读取"
permission write "新增"`}} {
		if _, err := preview(strings.Replace(candidate, pair[0], pair[1], 1)); err == nil {
			t.Fatal("accepted non-equivalent candidate", pair)
		}
	}
	m, err := preview(candidate)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Changes) < 2 || len(m.Operations) != 1 || m.Digest == "" {
		t.Fatalf("bad preview: %+v", m)
	}
	if b, _, err := required(dir, APIFile); err != nil || !bytes.Equal(b, legacy) {
		t.Fatal("preview mutated the source")
	}
	write(t, dir, impl, append(src, []byte("// changed\n")...))
	if _, err := workspace.Apply(t.Context(), dir, m.Plan); err == nil {
		t.Fatal("stale plan applied")
	}
	write(t, dir, impl, src)
	again, err := preview(candidate)
	if err != nil || again.Digest != m.Digest {
		t.Fatalf("unstable plan: %v", err)
	}
	if _, err := workspace.Apply(t.Context(), dir, again.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, APIFile)); !os.IsNotExist(err) {
		t.Fatal("legacy source still present")
	}
	if b, _, err := required(dir, impl); err != nil || !bytes.Equal(b, src) {
		t.Fatal("handwritten code changed")
	}
	done, err := preview(candidate)
	if err != nil || !done.AlreadyApplied || len(done.Changes) != 0 {
		t.Fatalf("repeat: %v %+v", err, done.Changes)
	}
	run(t, dir, "mod", "tidy")
	run(t, dir, "build", "-mod=readonly", "./...")
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
}
