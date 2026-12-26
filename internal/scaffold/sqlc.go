package scaffold

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

const sqlcCommand = "github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0"
const sqlcOutput = "internal/postgres/sqlc"
const sqlcReceipt = sqlcOutput + ".gen.sha256"

// CheckSQLC rebuilds the complete set in a clean directory. sqlc diff alone
// accepts an extra generated file after a query has been removed. This check
// runs only in the normal CLI, never during independent approval or app planning.
func CheckSQLC(ctx context.Context, dir string, p *manifest.Project) error {
	if p == nil || p.Kind != "domain" || !p.Postgres {
		return nil
	}
	return sqlcFiles(ctx, dir, p, nil)
}

// GenerateSQLC is the database phase of make gen. An update needs either
// unchanged output from the previous run or a byte-exact initial adoption.
func GenerateSQLC(ctx context.Context, dir string) error {
	raw, project, err := workspace.ReadFile(dir, ".appkit.yml", 1<<20)
	if err != nil {
		return err
	}
	p, err := manifest.ParseV2(raw)
	if err != nil {
		return err
	}
	if p.Kind != "domain" || !p.Postgres {
		return fmt.Errorf("gen sqlc 仅适用于启用 PostgreSQL 的 v2 域")
	}
	return sqlcFiles(ctx, dir, p, &project)
}

func sqlcFiles(ctx context.Context, dir string, p *manifest.Project, update *workspace.File) error {
	files, err := renderFiles("domain", []fileSpec{
		{"sqlc.yaml.tmpl", "sqlc.yaml"}, {"queries.sql.tmpl", "db/queries/example.sql"},
	}, newData(Options{Name: p.Domain}, ""))
	if err != nil {
		return err
	}
	raw, config, err := workspace.ReadFile(dir, "sqlc.yaml", 1<<20)
	if err != nil {
		return err
	}
	if !config.Exists {
		return fmt.Errorf("缺少 sqlc.yaml，请恢复脚手架配置")
	}
	if err := validateSQLC(raw, files["sqlc.yaml"]); err != nil {
		return err
	}
	before := map[string]workspace.File{config.Path: config}
	for _, name := range []string{"db/schema.sql", "db/schema.lock.json"} {
		_, state, err := workspace.ReadFile(dir, name, 1<<20)
		if err != nil {
			return err
		}
		if state.Exists {
			return fmt.Errorf("%s: 旧快照已停用，请核对后移除，sqlc 只从 db/migrations 生成", name)
		}
		before[name] = state
	}
	if update != nil {
		before[update.Path] = *update
	}
	var guards []workspace.DirectorySnapshot
	var userQueries, queries []string
	for _, path := range []string{sqlcOutput, "db/queries", "db/migrations"} {
		snap, err := workspace.CaptureDirectory(dir, path)
		if err != nil {
			return err
		}
		guards = append(guards, snap)
		if path == "db/queries" {
			// Match copySQL's input set. Keep every entry in the directory
			// guard, including placeholders that are never copied to sqlc.
			for _, entry := range snap.Entries {
				if entry.Kind == workspace.DirectoryFile && strings.HasSuffix(entry.Path, ".sql") {
					userQueries = append(userQueries, entry.Path)
					queries = append(queries, entry.Path)
				}
			}
		}
	}
	crudData, crudState, err := workspace.ReadFile(dir, "gen/infra/crud.gen.sql", 8<<20)
	if err != nil {
		return err
	}
	hasCRUD := crudState.Exists && bytes.Contains(crudData, []byte("-- name:"))
	if hasCRUD {
		before[crudState.Path] = crudState
		queries = append(queries, crudState.Path)
		snap, err := workspace.CaptureDirectory(dir, "gen/infra")
		if err != nil {
			return err
		}
		guards = append(guards, snap)
	}
	receipt, receiptState, err := workspace.ReadFile(dir, sqlcReceipt, 1<<20)
	if err != nil {
		return err
	}
	before[sqlcReceipt] = receiptState
	actual, err := os.ReadDir(filepath.Join(dir, sqlcOutput))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	// A pristine new domain intentionally has no sqlc package or dependencies.
	if update == nil && !receiptState.Exists && len(actual) == 0 && len(userQueries) == 1 && userQueries[0] == "example.sql" {
		src, _, e := workspace.ReadFile(dir, "db/queries/example.sql", 8<<20)
		if e != nil {
			return e
		}
		if bytes.Equal(src, files["db/queries/example.sql"]) {
			return nil
		}
	}
	current := make(map[string][]byte, len(actual))
	for _, entry := range actual {
		path := sqlcOutput + "/" + entry.Name()
		data, state, err := workspace.ReadFile(dir, path, 8<<20)
		if err != nil {
			return err
		}
		if !state.Exists || !strings.HasSuffix(path, ".go") {
			return fmt.Errorf("%s: sqlc 多余文件，拒绝改写", path)
		}
		current[path], before[path] = data, state
	}
	// sqlc rejects an empty query set. Its managed output is empty in
	// this case, including after Git omits the last empty input directory.
	expected := make(map[string][]byte)
	if len(queries) > 0 {
		expected, err = rebuildSQLC(ctx, dir, files["sqlc.yaml"], hasCRUD, crudData, before)
		if err != nil {
			return err
		}
	}
	if update == nil {
		for _, k := range slices.Sorted(maps.Keys(expected)) {
			if !bytes.Equal(expected[k], current[k]) {
				return fmt.Errorf("%s: sqlc 生成物缺失或内容已变化，请运行 make gen", k)
			}
		}
		for _, f := range actual {
			k := sqlcOutput + "/" + f.Name()
			if _, ok := expected[k]; !ok {
				return fmt.Errorf("%s: sqlc 多余文件，请运行 make gen 或核对存量生成物", k)
			}
		}
		if receiptState.Exists && !bytes.Equal(receipt, sqlcHashes(expected)) {
			return fmt.Errorf("%s: sqlc 生成记录与重建结果不符", sqlcReceipt)
		}
		return nil
	}
	return applySQLC(ctx, dir, before, guards, receipt, current, expected)
}

func rebuildSQLC(ctx context.Context, dir string, cfg []byte, hasCRUD bool, crudData []byte, before map[string]workspace.File) (map[string][]byte, error) {
	tmp, err := os.MkdirTemp("", "appkit-sqlc-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	effectiveCfg := cfg
	if hasCRUD {
		effectiveCfg = bytes.Replace(cfg, []byte(`queries: "db/queries"`), []byte("queries:\n      - \"db/queries\"\n      - \"gen/infra/crud.gen.sql\""), 1)
		crudDst := filepath.Join(tmp, "gen/infra/crud.gen.sql")
		if err := os.MkdirAll(filepath.Dir(crudDst), 0700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(crudDst, crudData, 0600); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "sqlc.yaml"), effectiveCfg, 0600); err != nil {
		return nil, err
	}
	for _, input := range []string{"db/migrations", "db/queries"} {
		if err := copySQL(dir, tmp, input, before); err != nil {
			return nil, err
		}
	}
	cmd := exec.CommandContext(ctx, "go", "run", sqlcCommand, "generate", "--no-remote")
	cmd.Dir = tmp
	cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=")
	if out, e := cmd.CombinedOutput(); e != nil {
		return nil, fmt.Errorf("sqlc 重建失败 (%s): %w\n%s", sqlcCommand, e, out)
	}
	want, err := os.ReadDir(filepath.Join(tmp, sqlcOutput))
	if err != nil {
		return nil, err
	}
	expected := make(map[string][]byte, len(want))
	for _, entry := range want {
		path := sqlcOutput + "/" + entry.Name()
		if !entry.Type().IsRegular() || !strings.HasSuffix(path, ".go") {
			return nil, fmt.Errorf("%s: sqlc 输出类型无效", path)
		}
		generated, e := os.ReadFile(filepath.Join(tmp, path))
		if e != nil {
			return nil, e
		}
		expected[path] = generated
		if _, ok := before[path]; !ok {
			before[path] = workspace.File{Path: path}
		}
	}
	return expected, nil
}

// This receipt is local conflict detection, never an authorization mechanism.
// The independent check above always rebuilds from SQL, even with a receipt.
func sqlcHashes(files map[string][]byte) []byte {
	var out bytes.Buffer
	out.WriteString("# Code generated by appkit gen sqlc. DO NOT EDIT.\n")
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(&out, "%x  %s\n", sha256.Sum256(files[name]), name)
	}
	return out.Bytes()
}

func applySQLC(ctx context.Context, dir string, before map[string]workspace.File, guards []workspace.DirectorySnapshot, receipt []byte, current, expected map[string][]byte) error {
	if before[sqlcReceipt].Exists {
		if !bytes.Equal(receipt, sqlcHashes(current)) {
			return fmt.Errorf("%s: 生成记录与现有文件不一致，拒绝覆盖，请核对并恢复上次生成的文件集", sqlcReceipt)
		}
	} else {
		for _, name := range slices.Sorted(maps.Keys(current)) {
			if !bytes.Equal(current[name], expected[name]) {
				return fmt.Errorf("%s: 无生成记录且与当前 SQL 重建结果不一致，请先恢复原始输入与生成物后运行 make gen", name)
			}
		}
	}
	empty := len(expected) == 0
	expected[sqlcReceipt] = sqlcHashes(expected)
	current[sqlcReceipt] = receipt
	changes := make([]workspace.Change, 0, len(before))
	for _, name := range slices.Sorted(maps.Keys(before)) {
		c := workspace.Change{Path: name, Operation: workspace.OperationAssert}
		if data, ok := expected[name]; ok {
			if !bytes.Equal(data, current[name]) {
				if before[name].Exists && name != sqlcReceipt && !bytes.HasPrefix(current[name], []byte("// Code generated by sqlc. DO NOT EDIT.\n")) {
					return fmt.Errorf("%s: 无法确认现有文件归属，拒绝覆盖", name)
				}
				c.Operation, c.Mode, c.Content = workspace.OperationCreate, 0644, data
				if before[name].Exists {
					c.Operation = workspace.OperationUpdate
				}
			}
		} else if data, ok := current[name]; ok {
			src := strings.TrimSuffix(filepath.Base(name), ".go")
			isQuery := strings.HasSuffix(name, ".sql.go") && bytes.Contains(data, []byte("\n// source: "+src+"\n"))
			isHelper := empty && (name == sqlcOutput+"/db.go" || name == sqlcOutput+"/models.go" || name == sqlcOutput+"/querier.go")
			if !(isQuery || isHelper) || !bytes.HasPrefix(data, []byte("// Code generated by sqlc. DO NOT EDIT.\n")) {
				return fmt.Errorf("%s: 无法确认旧查询归属，拒绝删除", name)
			}
			c.Operation = workspace.OperationDelete
		}
		changes = append(changes, c)
	}
	plan, err := workspace.BuildPlanWithGuards(dir, changes, guards)
	if err != nil {
		return err
	}
	for _, f := range plan.Preconditions() {
		if f != before[f.Path] {
			return fmt.Errorf("%s: sqlc 生成期间文件已变更，请重试", f.Path)
		}
	}
	if plan.SnapshotDigest() != plan.FinalDigest() {
		_, err = workspace.Apply(ctx, dir, plan)
	}
	return err
}

// Never load generator plugins, inputs or output paths from the checkout.
func validateSQLC(raw, standard []byte) error {
	var got, want map[string]any
	if err := manifest.Strict(raw, &got); err != nil {
		return fmt.Errorf("sqlc.yaml: %w", err)
	}
	if err := manifest.Strict(standard, &want); err != nil {
		return err
	}
	if !reflect.DeepEqual(got, want) {
		return fmt.Errorf("sqlc.yaml: 请使用受管配置，schema 只允许 db/migrations")
	}
	return nil
}

func copySQL(dir, tmp, root string, before map[string]workspace.File) error {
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
		before[path] = state
		dst := filepath.Join(tmp, path)
		if e := os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
			return e
		}
		return os.WriteFile(dst, data, 0600)
	})
}
