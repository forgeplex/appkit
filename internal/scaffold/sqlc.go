package scaffold

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

const sqlcCommand = "github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0"
const sqlcOutput = "internal/postgres/sqlc"

// CheckSQLC rebuilds the complete set in a clean directory. sqlc diff alone
// accepts an extra generated file after a query has been removed. This check
// is only for the normal CLI, never for approval, planning or generation.
func CheckSQLC(ctx context.Context, dir string, p *manifest.Project) error {
	if p == nil || p.Kind != "domain" || !p.Postgres {
		return nil
	}
	files, err := renderFiles("domain", []fileSpec{
		{"sqlc.yaml.tmpl", "sqlc.yaml"}, {"queries.sql.tmpl", "db/queries/example.sql"},
	}, newData(Options{Name: p.Domain}, ""))
	if err != nil {
		return err
	}
	cfg, schema, err := sqlcConfig(dir, files["sqlc.yaml"])
	if err != nil {
		return err
	}
	actual, err := os.ReadDir(filepath.Join(dir, sqlcOutput))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	// A pristine new domain intentionally has no sqlc package or dependencies.
	queries, err := os.ReadDir(filepath.Join(dir, "db/queries"))
	if err != nil {
		return err
	}
	if len(actual) == 0 && len(queries) == 1 && queries[0].Name() == "example.sql" && schema == "db/migrations" {
		src, _, e := workspace.ReadFile(dir, "db/queries/example.sql", 8<<20)
		if e != nil {
			return e
		}
		if bytes.Equal(src, files["db/queries/example.sql"]) {
			return nil
		}
	}
	tmp, err := os.MkdirTemp("", "appkit-sqlc-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, "sqlc.yaml"), cfg, 0600); err != nil {
		return err
	}
	for _, input := range []string{schema, "db/queries"} {
		if err := copySQL(dir, tmp, input); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, "go", "run", sqlcCommand, "generate", "--no-remote")
	cmd.Dir = tmp
	cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=")
	if out, e := cmd.CombinedOutput(); e != nil {
		return fmt.Errorf("sqlc 重建失败 (%s): %w\n%s", sqlcCommand, e, out)
	}
	want, err := os.ReadDir(filepath.Join(tmp, sqlcOutput))
	if err != nil {
		return err
	}
	expected := make(map[string]bool, len(want))
	for _, entry := range want {
		expected[entry.Name()] = true
		path := sqlcOutput + "/" + entry.Name()
		generated, e := os.ReadFile(filepath.Join(tmp, path))
		if e != nil {
			return e
		}
		current, state, e := workspace.ReadFile(dir, path, 8<<20)
		if e != nil {
			return e
		}
		if !state.Exists || !bytes.Equal(generated, current) {
			return fmt.Errorf("%s: sqlc 生成物缺失或内容已变化，请运行 make gen", path)
		}
	}
	for _, entry := range actual {
		if !expected[entry.Name()] {
			return fmt.Errorf("%s/%s: sqlc 多余文件，请核对已重命名或删除的查询并移除旧文件", sqlcOutput, entry.Name())
		}
	}
	return nil
}

// Only run the built-in configuration. Both migration and snapshot inputs
// are supported. Never load generator plugins or output paths from a checkout.
func sqlcConfig(dir string, standard []byte) ([]byte, string, error) {
	raw, state, err := workspace.ReadFile(dir, "sqlc.yaml", 1<<20)
	if err != nil {
		return nil, "", err
	}
	if !state.Exists {
		return nil, "", fmt.Errorf("缺少 sqlc.yaml，请恢复脚手架配置")
	}
	var got map[string]any
	if err := manifest.Strict(raw, &got); err != nil {
		return nil, "", fmt.Errorf("sqlc.yaml: %w", err)
	}
	for _, schema := range []string{"db/migrations", "db/schema.sql"} {
		trusted := bytes.Replace(standard, []byte(`schema: "db/migrations"`), []byte(`schema: "`+schema+`"`), 1)
		var want map[string]any
		if err := manifest.Strict(trusted, &want); err != nil {
			return nil, "", err
		}
		if reflect.DeepEqual(got, want) {
			return trusted, schema, nil
		}
	}
	return nil, "", fmt.Errorf("sqlc.yaml: 请使用受管配置，仅支持 db/migrations 或 db/schema.sql")
}

func copySQL(dir, tmp, root string) error {
	return fs.WalkDir(os.DirFS(dir), root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(tmp, path), 0700)
		}
		if !strings.HasSuffix(path, ".sql") {
			return nil
		}
		data, state, e := workspace.ReadFile(dir, path, 8<<20)
		if e != nil {
			return e
		}
		if !state.Exists {
			return fmt.Errorf("%s: SQL 输入已变化，请重试", path)
		}
		dst := filepath.Join(tmp, path)
		if e := os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
			return e
		}
		return os.WriteFile(dst, data, 0600)
	})
}
