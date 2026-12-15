package schemadoc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/pgmigrate"
)

// Introspect 把 db/migrations 应用到一次性临时库，再从 pg_catalog 读回结构。
//
// 为什么建临时库而不是直接读 o.DSN 指的库：产出必须是 db/migrations 的纯函数。
// 直接读现有开发库的话，谁手工 ALTER 过一次，生成物就跟着歪，而 CI 上是干净库，
// 于是本地绿、CI 红，且没人看得出为什么。用一个新库名建库也不可能毁掉已有数据。
//
// 为什么不用 pg_dump：它要求客户端版本 ≥ 服务端（CI runner 上的 client 可能低于
// postgres:18），要额外装二进制，而关系图需要的外键结构无论如何都得查 catalog。
// CLI 本来就已经链接了 pgx，这条路零新依赖。
func Introspect(ctx context.Context, o Options) (Schema, error) {
	return replay(ctx, o, true)
}

// Replay verifies migrations even when a domain publishes no schema docs.
// It uses the same runner, disposable database and cleanup as Introspect.
func Replay(ctx context.Context, o Options) error {
	_, err := replay(ctx, o, false)
	return err
}

func replay(ctx context.Context, o Options, inspect bool) (result Schema, resultErr error) {
	if o.DSN == "" {
		return Schema{}, fmt.Errorf("需要一个 Postgres 连接串：设 TEST_DATABASE_URL 或传 -dsn" +
			"（迁移会应用到由它派生的一次性临时库，不会动这个库本身）")
	}
	if o.Schema == "" {
		return Schema{}, fmt.Errorf("缺少 schema 名（.appkit.yml 的 domain）")
	}
	if !schemaNameRE.MatchString(o.Schema) {
		return Schema{}, fmt.Errorf("schema 名须匹配 %s", schemaNameRE)
	}
	source := o.Migrations
	if source == nil {
		migDir := filepath.Join(o.Dir, filepath.FromSlash(migrationsDir))
		if info, err := os.Stat(migDir); err != nil {
			return Schema{}, fmt.Errorf("找不到迁移目录 %s: %w", migrationsDir, err)
		} else if !info.IsDir() {
			return Schema{}, fmt.Errorf("%s 不是迁移目录", migrationsDir)
		}
		source = os.DirFS(migDir)
	}
	if _, err := fs.ReadDir(source, "."); err != nil {
		return Schema{}, fmt.Errorf("读取迁移快照: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Schema{}, err
	}

	cfg, err := pgxpool.ParseConfig(o.DSN)
	if err != nil {
		return Schema{}, connectionFailure("解析连接串", err)
	}
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		return Schema{}, connectionFailure("连接数据库", err)
	}
	defer func() { resultErr = errors.Join(resultErr, closeAdmin(ctx, admin)) }()

	tmp, err := tempDBName()
	if err != nil {
		return Schema{}, err
	}
	quoted := pgx.Identifier{tmp}.Sanitize()
	// CREATE may complete on the server even when the caller loses the response.
	// Attempt cleanup for that uncertain outcome too, but never drop a database
	// whose CREATE explicitly failed because that name was already present.
	cleanup := true
	defer func() {
		if cleanup {
			resultErr = errors.Join(resultErr, cleanupDatabase(ctx, tmp, func(cctx context.Context) (scratchAdmin, error) {
				return pgx.ConnectConfig(cctx, cfg.ConnConfig.Copy())
			}))
		}
	}()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P04" {
			cleanup = false
		}
		return Schema{}, connectionFailure("创建临时库 "+tmp, err)
	}

	tmpCfg := cfg.Copy()
	tmpCfg.ConnConfig.Database = tmp
	pool, err := pgxpool.NewWithConfig(ctx, tmpCfg)
	if err != nil {
		return Schema{}, connectionFailure("连接临时库 "+tmp, err)
	}
	defer pool.Close()

	// 复用生产的迁移 runner：产出因此是服务启动时同一条代码路径派生的，
	// 而不是另写一遍 SQL 解析——那种副本迟早会和真实行为分叉。
	set := appkit.MigrationSet{Schema: o.Schema, FS: source, Module: o.Schema}
	if err := pgmigrate.Runner(pool)(ctx, []appkit.MigrationSet{set}); err != nil {
		return Schema{}, fmt.Errorf("应用 %s: %w", migrationsDir, redactConnectionFailure("连接临时库 "+tmp, err))
	}
	if !inspect {
		return Schema{}, nil
	}
	result, resultErr = readCatalog(ctx, pool, o.Schema)
	resultErr = redactConnectionFailure("读取临时库 "+tmp+" 的结构", resultErr)
	return result, resultErr
}

var schemaNameRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

const scratchCleanupTimeout = 5 * time.Second

type scratchAdmin interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Close(context.Context) error
}

// cleanupDatabase gets a fresh connection: cancellation may have closed the
// original admin connection. Cleanup ignores caller cancellation but has its own
// fixed budget. Failures retain the generated database name for manual recovery.
func cleanupDatabase(ctx context.Context, name string, connect func(context.Context) (scratchAdmin, error)) (resultErr error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scratchCleanupTimeout)
	defer cancel()
	admin, err := connect(ctx)
	if err != nil {
		return connectionFailure("清理临时库 "+name+"：连接管理库失败", err)
	}
	defer func() {
		if err := admin.Close(ctx); err != nil {
			resultErr = errors.Join(resultErr, connectionFailure("清理临时库 "+name+"：关闭管理连接失败", err))
		}
	}()
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
		return connectionFailure("清理临时库 "+name+" 失败（可能需要人工删除）", err)
	}
	return nil
}

func closeAdmin(ctx context.Context, admin scratchAdmin) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scratchCleanupTimeout)
	defer cancel()
	if err := admin.Close(ctx); err != nil {
		return connectionFailure("关闭管理连接失败", err)
	}
	return nil
}

// Driver parse/connect errors can embed a complete DSN and password. Only safe
// operation metadata, SQLSTATE and cancellation identity leave this boundary.
func connectionFailure(operation string, err error) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w", operation, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", operation, context.DeadlineExceeded)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%s: PostgreSQL SQLSTATE %s", operation, pgErr.Code)
	}
	return fmt.Errorf("%s：失败（连接详情已隐藏）", operation)
}

// Pools connect lazily and can reconnect between queries. A successful admin
// connection therefore does not make wrapped migration/catalog errors safe.
// Strip driver connection details anywhere in their chains, while preserving
// ordinary SQL diagnostics (including migration filenames and SQLSTATE).
func redactConnectionFailure(operation string, err error) error {
	var connectErr *pgconn.ConnectError
	var parseErr *pgconn.ParseConfigError
	if errors.As(err, &connectErr) || errors.As(err, &parseErr) {
		return connectionFailure(operation, err)
	}
	return err
}

func tempDBName() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("生成临时库名: %w", err)
	}
	return "appkit_schema_" + hex.EncodeToString(b[:]), nil
}

// relation 是 readCatalog 内部用的中间态：oid 与 attnum→列名 只在读取期需要，
// 不进 Schema——Schema 是给渲染看的模型，塞进 oid 只会让纯函数测试难写。
type relation struct {
	oid   uint32
	table Table
	attrs map[int16]string
}

func readCatalog(ctx context.Context, pool *pgxpool.Pool, schema string) (Schema, error) {
	rels, err := readRelations(ctx, pool, schema)
	if err != nil {
		return Schema{}, err
	}
	// 策略挂到所属表上：未 ENABLE 但挂了策略的表也标出来（RLS 零值 +
	// 策略），渲染层会点出这个「装饰态」而不是装作没有。
	pols, err := readPolicies(ctx, pool, schema)
	if err != nil {
		return Schema{}, err
	}
	for i := range rels {
		if p := pols[rels[i].table.Name]; len(p) > 0 {
			if rels[i].table.RLS == nil {
				rels[i].table.RLS = &RLS{}
			}
			rels[i].table.RLS.Policies = p
		}
	}
	attrs := map[uint32]map[int16]string{}
	names := map[uint32]string{}
	for i := range rels {
		if err := readColumns(ctx, pool, &rels[i]); err != nil {
			return Schema{}, err
		}
		attrs[rels[i].oid] = rels[i].attrs
		names[rels[i].oid] = rels[i].table.Name
	}
	for i := range rels {
		if err := readConstraints(ctx, pool, &rels[i], attrs, names); err != nil {
			return Schema{}, err
		}
		if err := readIndexes(ctx, pool, &rels[i]); err != nil {
			return Schema{}, err
		}
		if err := readTriggers(ctx, pool, &rels[i]); err != nil {
			return Schema{}, err
		}
	}

	s := Schema{Name: schema, Tables: make([]Table, 0, len(rels))}
	for _, r := range rels {
		s.Tables = append(s.Tables, r.table)
	}
	sort.Slice(s.Tables, func(i, j int) bool { return s.Tables[i].Name < s.Tables[j].Name })

	if err := rejectUnsupportedTypes(ctx, pool, schema); err != nil {
		return Schema{}, err
	}
	if err := rejectLooseSequences(ctx, pool, schema); err != nil {
		return Schema{}, err
	}
	if s.Enums, err = readEnums(ctx, pool, schema); err != nil {
		return Schema{}, err
	}
	if s.Functions, err = readFunctions(ctx, pool, schema); err != nil {
		return Schema{}, err
	}
	return s, nil
}

// unsupported 报告一个「渲染不了」的特性。
//
// 这是本包的硬规矩：渲染不了就报错，绝不输出看起来像 DDL、实际漏掉了约束的东西。
// 会有人读它并当真——一份残缺但可信的 schema 视图，比没有视图危险得多。
func unsupported(table, feature string) error {
	return fmt.Errorf("%s：appkit schema 尚不支持渲染「%s」。"+
		"生成一份漏掉它的 DDL 会误导读者，因此这里直接失败——"+
		"请到 appkit 提 issue 补上渲染支持", table, feature)
}

func readRelations(ctx context.Context, pool *pgxpool.Pool, schema string) ([]relation, error) {
	const q = `
SELECT c.oid, c.relname, c.relkind::text,
       COALESCE(obj_description(c.oid, 'pg_class'), ''),
       c.relispartition, c.relrowsecurity, c.relforcerowsecurity, c.relhassubclass,
       CASE WHEN c.relkind = 'p' THEN pg_get_partkeydef(c.oid) ELSE '' END,
       CASE WHEN c.relispartition THEN EXISTS (
           SELECT 1 FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent
           WHERE i.inhrelid = c.oid AND p.relnamespace = c.relnamespace AND p.relkind = 'p'
       ) ELSE false END,
       EXISTS (
           SELECT 1 FROM pg_inherits i JOIN pg_class ch ON ch.oid = i.inhrelid
           WHERE i.inhparent = c.oid AND ch.relnamespace <> c.relnamespace
       ),
       CASE WHEN c.relkind IN ('v','m') THEN pg_get_viewdef(c.oid, true) ELSE '' END
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relkind NOT IN ('i','I','S','t')
ORDER BY c.relname`
	rows, err := pool.Query(ctx, q, schema)
	if err != nil {
		return nil, fmt.Errorf("查询 schema %q 的表: %w", schema, err)
	}
	defer rows.Close()

	var out []relation
	for rows.Next() {
		var (
			r                                         relation
			kind, viewDef                             string
			partition, rls, forced                    bool
			hasSubclasses, localParent, externalChild bool
		)
		if err := rows.Scan(&r.oid, &r.table.Name, &kind, &r.table.Comment,
			&partition, &rls, &forced, &hasSubclasses, &r.table.PartitionKey, &localParent, &externalChild, &viewDef); err != nil {
			return nil, fmt.Errorf("读取表清单: %w", err)
		}
		switch kind {
		case kindRelTable:
			r.table.Kind = KindTable
		case kindRelView:
			r.table.Kind, r.table.ViewDef = KindView, viewDef
		case kindRelMat:
			r.table.Kind, r.table.ViewDef = KindMatView, viewDef
		case "p":
			if partition {
				return nil, unsupported(r.table.Name, "多级分区")
			}
			if externalChild {
				return nil, unsupported(r.table.Name, "跨 schema 分区")
			}
			if r.table.PartitionKey == "" {
				return nil, unsupported(r.table.Name, "缺少分区键")
			}
			r.table.Kind = KindTable
		case "f":
			return nil, unsupported(r.table.Name, "外部表")
		case "c":
			return nil, unsupported(r.table.Name, "独立复合类型")
		default:
			return nil, unsupported(r.table.Name, "relkind "+kind)
		}
		switch {
		case partition:
			// 只展示逻辑表。按日期轮转的子分区由运维任务创建，
			// 其边界、索引和策略不属于父表的文档或漂移检查范围。
			if !localParent {
				return nil, unsupported(r.table.Name, "跨 schema 分区")
			}
			continue
		case hasSubclasses && kind != "p":
			return nil, unsupported(r.table.Name, "表继承")
		}
		// RLS 是租户域的常态（pgtx.TenantPolicySQL），如实读取并渲染；
		// 未 ENABLE 但挂了策略的「装饰态」也照实读——渲染层会点出来。
		if rls {
			r.table.RLS = &RLS{Enabled: true, Force: forced}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// readPolicies 读 schema 的全部行级安全策略，按表名分组。
func readPolicies(ctx context.Context, pool *pgxpool.Pool, schema string) (map[string][]RLSPolicy, error) {
	rows, err := pool.Query(ctx, `
SELECT tablename, policyname, cmd,
       COALESCE(roles::text, ''), COALESCE(qual, ''), COALESCE(with_check, '')
FROM pg_policies
WHERE schemaname = $1
ORDER BY tablename, policyname`, schema)
	if err != nil {
		return nil, fmt.Errorf("查询 schema %q 的 RLS 策略: %w", schema, err)
	}
	defer rows.Close()

	out := map[string][]RLSPolicy{}
	for rows.Next() {
		var table string
		var p RLSPolicy
		if err := rows.Scan(&table, &p.Name, &p.Cmd, &p.Roles, &p.Using, &p.WithCheck); err != nil {
			return nil, fmt.Errorf("读取 RLS 策略: %w", err)
		}
		out[table] = append(out[table], p)
	}
	return out, rows.Err()
}

func readColumns(ctx context.Context, pool *pgxpool.Pool, r *relation) error {
	const q = `
SELECT a.attnum, a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull,
       COALESCE(pg_get_expr(d.adbin, d.adrelid), ''),
       a.attidentity::text, a.attgenerated::text,
       COALESCE(col_description(a.attrelid, a.attnum), '')
FROM pg_attribute a
LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY a.attnum`
	rows, err := pool.Query(ctx, q, r.oid)
	if err != nil {
		return fmt.Errorf("查询 %s 的列: %w", r.table.Name, err)
	}
	defer rows.Close()

	r.attrs = map[int16]string{}
	for rows.Next() {
		var (
			num                 int16
			c                   Column
			identity, generated string
		)
		if err := rows.Scan(&num, &c.Name, &c.Type, &c.NotNull, &c.Default,
			&identity, &generated, &c.Comment); err != nil {
			return fmt.Errorf("读取 %s 的列: %w", r.table.Name, err)
		}
		if generated != "" {
			mode := map[string]string{"s": "STORED", "v": "VIRTUAL"}[generated]
			if mode == "" || c.Default == "" || identity != "" {
				return unsupported(r.table.Name+"."+c.Name, "未知生成列定义")
			}
			// 生成表达式与默认值都存放在 pg_attrdef，不能同时渲染。
			c.Generated = "GENERATED ALWAYS AS (" + c.Default + ") " + mode
			c.Default = ""
		}
		switch identity {
		case "a":
			c.Identity = "GENERATED ALWAYS AS IDENTITY"
		case "d":
			c.Identity = "GENERATED BY DEFAULT AS IDENTITY"
		}
		r.attrs[num] = c.Name
		r.table.Columns = append(r.table.Columns, c)
	}
	return rows.Err()
}

func readConstraints(ctx context.Context, pool *pgxpool.Pool, r *relation,
	attrs map[uint32]map[int16]string, names map[uint32]string) error {
	const q = `
SELECT con.conname, con.contype::text, pg_get_constraintdef(con.oid),
       con.confrelid, COALESCE(con.conkey, '{}'), COALESCE(con.confkey, '{}')
FROM pg_constraint con
WHERE con.conrelid = $1 AND con.conparentid = 0
ORDER BY con.conname`
	rows, err := pool.Query(ctx, q, r.oid)
	if err != nil {
		return fmt.Errorf("查询 %s 的约束: %w", r.table.Name, err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			c               Constraint
			typ             string
			refOID          uint32
			conkey, confkey []int16
		)
		if err := rows.Scan(&c.Name, &typ, &c.Def, &refOID, &conkey, &confkey); err != nil {
			return fmt.Errorf("读取 %s 的约束: %w", r.table.Name, err)
		}
		switch ConstraintType(typ) {
		case ConstraintPrimaryKey, ConstraintUnique, ConstraintForeignKey, ConstraintCheck:
			c.Type = ConstraintType(typ)
		case ConstraintExclusion:
			// 排他约束可以包含表达式，conkey 对应位置为 0。
			// 保留完整定义，不把表达式当作普通列或唯一键。
			c.Type = ConstraintExclusion
			conkey = slices.DeleteFunc(conkey, func(n int16) bool { return n == 0 })
		default:
			continue // 't'：外键内部触发器约束等，不属于 schema 表面
		}
		if c.Columns, err = resolve(conkey, r.attrs); err != nil {
			return fmt.Errorf("%s 的约束 %s: %w", r.table.Name, c.Name, err)
		}
		if c.Type == ConstraintForeignKey {
			ref, ok := names[refOID]
			if !ok {
				return fmt.Errorf("%s 的外键 %s 指向 schema %q 之外的表——"+
					"跨 schema 外键会让域之间偷偷耦合，appkit check 本就禁止", r.table.Name, c.Name, r.table.Name)
			}
			c.RefTable = ref
			if c.RefColumns, err = resolve(confkey, attrs[refOID]); err != nil {
				return fmt.Errorf("%s 的外键 %s: %w", r.table.Name, c.Name, err)
			}
		}
		r.table.Constraints = append(r.table.Constraints, c)
	}
	return rows.Err()
}

// resolve 把 attnum 数组翻成列名。
func resolve(nums []int16, attrs map[int16]string) ([]string, error) {
	out := make([]string, 0, len(nums))
	for _, n := range nums {
		name, ok := attrs[n]
		if !ok {
			return nil, fmt.Errorf("列号 %d 找不到对应列", n)
		}
		out = append(out, name)
	}
	return out, nil
}

func readIndexes(ctx context.Context, pool *pgxpool.Pool, r *relation) error {
	// 排除约束自带的索引：它们已经在 CONSTRAINT 子句里出现过一次。
	const q = `
SELECT c.relname, pg_get_indexdef(i.indexrelid)
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
WHERE i.indrelid = $1
  AND NOT EXISTS (SELECT 1 FROM pg_constraint con WHERE con.conindid = i.indexrelid)
ORDER BY c.relname`
	rows, err := pool.Query(ctx, q, r.oid)
	if err != nil {
		return fmt.Errorf("查询 %s 的索引: %w", r.table.Name, err)
	}
	defer rows.Close()
	for rows.Next() {
		var i Index
		if err := rows.Scan(&i.Name, &i.Def); err != nil {
			return fmt.Errorf("读取 %s 的索引: %w", r.table.Name, err)
		}
		r.table.Indexes = append(r.table.Indexes, i)
	}
	return rows.Err()
}

func readTriggers(ctx context.Context, pool *pgxpool.Pool, r *relation) error {
	const q = `
SELECT tgname, pg_get_triggerdef(oid)
FROM pg_trigger WHERE tgrelid = $1 AND NOT tgisinternal ORDER BY tgname`
	rows, err := pool.Query(ctx, q, r.oid)
	if err != nil {
		return fmt.Errorf("查询 %s 的触发器: %w", r.table.Name, err)
	}
	defer rows.Close()
	for rows.Next() {
		var t Trigger
		if err := rows.Scan(&t.Name, &t.Def); err != nil {
			return fmt.Errorf("读取 %s 的触发器: %w", r.table.Name, err)
		}
		r.table.Triggers = append(r.table.Triggers, t)
	}
	return rows.Err()
}

func readEnums(ctx context.Context, pool *pgxpool.Pool, schema string) ([]Enum, error) {
	const q = `
SELECT t.typname, e.enumlabel
FROM pg_type t
JOIN pg_namespace n ON n.oid = t.typnamespace
JOIN pg_enum e ON e.enumtypid = t.oid
WHERE n.nspname = $1
ORDER BY t.typname, e.enumsortorder`
	rows, err := pool.Query(ctx, q, schema)
	if err != nil {
		return nil, fmt.Errorf("查询枚举类型: %w", err)
	}
	defer rows.Close()

	var out []Enum
	for rows.Next() {
		var name, label string
		if err := rows.Scan(&name, &label); err != nil {
			return nil, fmt.Errorf("读取枚举类型: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].Name != name {
			out = append(out, Enum{Name: name})
		}
		out[len(out)-1].Values = append(out[len(out)-1].Values, label)
	}
	return out, rows.Err()
}

func readFunctions(ctx context.Context, pool *pgxpool.Pool, schema string) ([]Function, error) {
	const q = `
SELECT p.proname,
       pg_get_function_identity_arguments(p.oid),
       pg_get_function_result(p.oid)
FROM pg_proc p
JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = $1
ORDER BY p.proname, pg_get_function_identity_arguments(p.oid)`
	rows, err := pool.Query(ctx, q, schema)
	if err != nil {
		return nil, fmt.Errorf("查询函数: %w", err)
	}
	defer rows.Close()

	var out []Function
	for rows.Next() {
		var f Function
		if err := rows.Scan(&f.Name, &f.Signature, &f.Returns); err != nil {
			return nil, fmt.Errorf("读取函数: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// rejectUnsupportedTypes 拦住 domain / range / multirange：它们参与列的类型定义，
// 漏掉就等于漏掉了一条约束。
func rejectUnsupportedTypes(ctx context.Context, pool *pgxpool.Pool, schema string) error {
	const q = `
SELECT t.typname, t.typtype::text
FROM pg_type t
JOIN pg_namespace n ON n.oid = t.typnamespace
WHERE n.nspname = $1 AND t.typtype IN ('d','r','m')
ORDER BY t.typname`
	name, typ, found, err := firstPair(ctx, pool, q, schema)
	if err != nil {
		return fmt.Errorf("查询自定义类型: %w", err)
	}
	if !found {
		return nil
	}
	return unsupported(schema+"."+name, map[string]string{
		"d": "domain 类型", "r": "range 类型", "m": "multirange 类型",
	}[typ])
}

// rejectLooseSequences 拦住不属于任何列的独立序列。属于 serial/identity 列的
// 序列不必单独渲染——列上的 nextval 默认值已经把它说清楚了。
func rejectLooseSequences(ctx context.Context, pool *pgxpool.Pool, schema string) error {
	const q = `
SELECT c.relname, ''
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relkind = 'S'
  AND NOT EXISTS (
    SELECT 1 FROM pg_depend d
    WHERE d.objid = c.oid AND d.classid = 'pg_class'::regclass AND d.deptype IN ('a','i'))
ORDER BY c.relname`
	name, _, found, err := firstPair(ctx, pool, q, schema)
	if err != nil {
		return fmt.Errorf("查询序列: %w", err)
	}
	if !found {
		return nil
	}
	return unsupported(schema+"."+name, "独立序列（不属于任何列）")
}

// firstPair 取两列查询的第一行，用于「有就报错」的守卫查询。
func firstPair(ctx context.Context, pool *pgxpool.Pool, q, arg string) (a, b string, found bool, err error) {
	rows, err := pool.Query(ctx, q, arg)
	if err != nil {
		return "", "", false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return "", "", false, rows.Err()
	}
	if err := rows.Scan(&a, &b); err != nil {
		return "", "", false, err
	}
	return a, b, true, nil
}
