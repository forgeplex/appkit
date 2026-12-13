package scaffold

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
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
	for _, data := range []string{strings.Replace(raw, "db/migrations", "db/schema.sql", 1), strings.Replace(raw, "db/queries", "../other", 1), strings.ReplaceAll(raw, sqlcOutput, "../../other"), raw + "\nplugins: []\n", raw + "\n---\n{}\n"} {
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
		cmd := exec.CommandContext(t.Context(), "go", "run", sqlcCommand, "generate", "--no-remote")
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("sqlc: %v\n%s", err, out)
		}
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

func TestManagedSQLCChangesOnlyUnmodifiedOutputs(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("uses pinned sqlc in the database suite")
	}
	dir, p := sqlcFixture(t)
	query := filepath.Join(dir, "db/queries/count.sql")
	renamed := filepath.Join(dir, "db/queries/renamed.sql")
	path := func(name string) string { return filepath.Join(dir, sqlcOutput, name) }
	write := func(file, data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	generate := func() {
		t.Helper()
		if err := GenerateSQLC(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		if err := CheckSQLC(t.Context(), dir, p); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(fragment string) {
		t.Helper()
		if err := GenerateSQLC(t.Context(), dir); err == nil || !strings.Contains(err.Error(), fragment) {
			t.Fatalf("wanted %q, got %v", fragment, err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	generate()
	baseline := readFile(t, dir, sqlcReceipt)
	write(query, "-- name: Count :one\nSELECT 1::bigint;\n")
	generate()
	generate()
	old := readFile(t, dir, sqlcOutput+"/count.sql.go")
	lock := readFile(t, dir, sqlcReceipt)
	write(query, "-- name: Count :one\nSELECT 2::bigint;\n")
	write(path("count.sql.go"), old+"// edited\n")
	reject("拒绝覆盖")
	if readFile(t, dir, sqlcOutput+"/count.sql.go") != old+"// edited\n" || readFile(t, dir, sqlcReceipt) != lock {
		t.Fatal("edited output was changed")
	}
	write(path("count.sql.go"), old)
	generate()
	if readFile(t, dir, sqlcOutput+"/count.sql.go") == old {
		t.Fatal("changed SQL not regenerated")
	}
	must(os.Rename(query, renamed))
	generate()
	if _, err := os.Stat(path("count.sql.go")); !os.IsNotExist(err) {
		t.Fatal("stale output", err)
	}
	saved := readFile(t, dir, sqlcOutput+"/renamed.sql.go")
	must(os.Remove(renamed))
	write(path("local.go"), "package sqlc\n")
	reject("拒绝覆盖")
	must(os.Remove(path("local.go")))
	write(path("renamed.sql.go"), saved+"// edited\n")
	reject("拒绝覆盖")
	if readFile(t, dir, sqlcOutput+"/renamed.sql.go") != saved+"// edited\n" {
		t.Fatal("deleted a modified file")
	}
	write(path("renamed.sql.go"), saved)
	generate()
	if _, err := os.Stat(path("renamed.sql.go")); !os.IsNotExist(err) {
		t.Fatal("renamed file retained", err)
	}
	if readFile(t, dir, sqlcReceipt) != baseline {
		t.Fatal("unexpected drift after query removal")
	}

	// Deleting the last query must also work after a clean checkout, where
	// Git no longer materializes db/queries. Never remove an edited helper.
	example := filepath.Join(dir, "db/queries/example.sql")
	original := readFile(t, dir, "db/queries/example.sql")
	must(os.Remove(example))
	if err := CheckSQLC(t.Context(), dir, p); err == nil || !strings.Contains(err.Error(), "多余文件") {
		t.Fatalf("expected stale output without queries, got %v", err)
	}
	db := readFile(t, dir, sqlcOutput+"/db.go")
	write(path("db.go"), db+"// local\n")
	reject("拒绝覆盖")
	if readFile(t, dir, sqlcOutput+"/db.go") != db+"// local\n" || readFile(t, dir, sqlcReceipt) != baseline {
		t.Fatal("modified helper or receipt changed")
	}
	write(path("db.go"), db)
	must(os.Remove(filepath.Dir(example)))
	generate()
	if entries, err := os.ReadDir(filepath.Join(dir, sqlcOutput)); err != nil || len(entries) != 0 {
		t.Fatalf("last query left output behind: %v, %v", entries, err)
	}
	must(os.Mkdir(filepath.Dir(example), 0755))
	generate()
	// Neither a tracked placeholder nor an empty subdirectory is a SQL input.
	placeholder := filepath.Join(dir, "db/queries/.gitkeep")
	write(placeholder, "retained\n")
	must(os.Mkdir(filepath.Join(dir, "db/queries/subdir"), 0755))
	generate()
	if readFile(t, dir, "db/queries/.gitkeep") != "retained\n" {
		t.Fatal("changed a non-SQL input")
	}
	write(example, original)
	generate()
	if readFile(t, dir, sqlcReceipt) != baseline {
		t.Fatal("restoring first query did not restore baseline")
	}

	// A legacy project can be adopted without hand-editing any output.
	must(os.Remove(filepath.Join(dir, sqlcReceipt)))
	write(path("unknown.sql.go"), old)
	reject("无生成记录")
	must(os.Remove(path("unknown.sql.go")))
	generate()
	write(filepath.Join(dir, sqlcReceipt), "unrecognized")
	reject("拒绝覆盖")
	if err := CheckSQLC(t.Context(), dir, p); err == nil {
		t.Fatal("check trusted a modified receipt")
	}
}

func TestSQLCGuardsBeforeWritingOrRemoving(t *testing.T) {
	dir, _ := sqlcFixture(t)
	if err := os.MkdirAll(filepath.Join(dir, sqlcOutput), 0755); err != nil {
		t.Fatal(err)
	}
	name := sqlcOutput + "/old.sql.go"
	raw := []byte("package sqlc\n")
	before := map[string]workspace.File{}
	current := map[string][]byte{name: raw}
	receipt := sqlcHashes(current)
	put := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), data, 0644); err != nil {
			t.Fatal(err)
		}
		_, f, err := workspace.ReadFile(dir, path, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = f
	}
	put(name, raw)
	put(sqlcReceipt, receipt)
	if err := applySQLC(t.Context(), dir, before, nil, receipt, current, map[string][]byte{}); err == nil || !strings.Contains(err.Error(), "拒绝删除") {
		t.Fatal(err)
	}
	if !bytes.Equal([]byte(readFile(t, dir, name)), raw) {
		t.Fatal("lost unowned file")
	}
	if err := applySQLC(t.Context(), dir, before, nil, receipt, map[string][]byte{name: raw}, map[string][]byte{name: []byte("different")}); err == nil || !strings.Contains(err.Error(), "拒绝覆盖") {
		t.Fatal("receipt alone must not authorize overwriting a hand-written file", err)
	}
	// Both the original file contents and the input directory set are bound.
	guards, err := workspace.CaptureDirectory(dir, "db/queries")
	if err != nil {
		t.Fatal(err)
	}
	put("db/queries/new.sql", []byte("SELECT 1;"))
	if err := applySQLC(t.Context(), dir, before, []workspace.DirectorySnapshot{guards}, receipt, map[string][]byte{name: raw}, map[string][]byte{name: raw}); err == nil {
		t.Fatal("accepted added input")
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := applySQLC(t.Context(), dir, before, nil, receipt, map[string][]byte{name: raw}, map[string][]byte{name: raw}); err == nil {
		t.Fatal("accepted replaced target")
	}
}

func TestSQLCRejectsRetiredSnapshotsBeforeGenerating(t *testing.T) {
	dir, project := sqlcFixture(t)
	t.Setenv("PATH", t.TempDir())
	for _, name := range []string{"db/schema.sql", "db/schema.lock.json"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("local edits"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, err := range []error{CheckSQLC(t.Context(), dir, project), GenerateSQLC(t.Context(), dir)} {
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("retired input %s: %v", name, err)
			}
		}
		if got := readFile(t, dir, name); got != "local edits" {
			t.Fatalf("modified retired file %s", name)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
}
