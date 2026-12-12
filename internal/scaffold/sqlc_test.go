package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func sqlcFixture(t *testing.T) (string, *manifest.Project) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sample")
	if err := Domain(Options{Name: "sample", Dir: dir, WorkflowRef: strings.Repeat("a", 40)}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := manifest.ParseV2([]byte(readFile(t, dir, ".appkit.yml")))
	if err != nil || p == nil {
		t.Fatalf("parse: %v", err)
	}
	return dir, p
}

func TestCheckSQLCInputs(t *testing.T) {
	dir, p := sqlcFixture(t)
	t.Setenv("PATH", t.TempDir()) // none of these cases should invoke a tool
	for _, project := range []*manifest.Project{nil, {Kind: "system"}, {Kind: "domain"}, p} {
		if err := CheckSQLC(t.Context(), dir, project); err != nil {
			t.Fatal(err)
		}
	}
	raw := readFile(t, dir, "sqlc.yaml")
	for _, data := range []string{strings.Replace(raw, "db/queries", "../other", 1), strings.ReplaceAll(raw, sqlcOutput, "../../other"), raw + "\nplugins: []\n", raw + "\n---\n{}\n"} {
		if err := os.WriteFile(filepath.Join(dir, "sqlc.yaml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := CheckSQLC(t.Context(), dir, p); err == nil || !strings.Contains(err.Error(), "sqlc.yaml") {
			t.Fatalf("config was not rejected: %v", err)
		}
	}
}

func TestCheckSQLCQueryLifecycle(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("uses pinned sqlc in the database suite")
	}
	dir, p := sqlcFixture(t)
	generate := func() {
		t.Helper()
		runSchemaAdoptionCommand(t, "go", dir, schemaAdoptionEnv(), "run", sqlcCommand, "generate", "--no-remote")
	}
	check := func(want string) {
		t.Helper()
		err := CheckSQLC(t.Context(), dir, p)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("expected %q, got %v", want, err)
		}
	}
	query := filepath.Join(dir, "db/queries/count.sql")
	writeQuery := func(sql string) {
		t.Helper()
		if err := os.WriteFile(query, []byte("-- name: Count :one\nSELECT "+sql+"::bigint;\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeQuery("1")
	check("生成物缺失")
	generate()
	check("")
	writeQuery("2")
	check("count.sql.go")
	generate()
	check("")
	renamed := filepath.Join(dir, "db/queries/size.sql")
	if err := os.Rename(query, renamed); err != nil {
		t.Fatal(err)
	}
	generate()
	check("count.sql.go: sqlc 多余文件")
	if err := os.Rename(renamed, query); err != nil {
		t.Fatal(err)
	}
	generate()
	check("size.sql.go: sqlc 多余文件")
	if err := os.Remove(query); err != nil {
		t.Fatal(err)
	}
	generate()
	check("多余文件")
}
