package pgtx

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// VerifyRole verifies that db connects to schema using a non-privileged
// application role (neither superuser nor BYPASSRLS) with
// current_user == session_user, matching login when non-empty, and that schema
// exists. It does not inspect tenant columns, RLS policies, or TenantLayout.
func VerifyRole(ctx context.Context, db DB, schema, login string) error {
	if !schemaRe.MatchString(schema) {
		return fmt.Errorf("pgtx: VerifyRole 的 schema 名 %q 不合法", schema)
	}
	if db == nil {
		return errors.New("pgtx: VerifyRole 需要数据库连接")
	}
	if pool, ok := db.(*pgxpool.Pool); ok && pool == nil {
		return errors.New("pgtx: VerifyRole 需要数据库连接")
	}
	var role, session string
	var exists, super, bypass bool
	if err := db.QueryRow(ctx, `SELECT current_user::text, session_user::text,
		EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname = $1),
		r.rolsuper, r.rolbypassrls
	FROM pg_catalog.pg_roles r
	WHERE r.rolname = current_user`, schema).
		Scan(&role, &session, &exists, &super, &bypass); err != nil {
		return fmt.Errorf("pgtx: 核验 %s 的连接身份: %w", schema, err)
	}
	var problems []string
	if !exists {
		problems = append(problems, schema+"：schema 不存在，请检查迁移目标")
	}
	if role != session || (login != "" && role != login) {
		problems = append(problems, fmt.Sprintf("连接身份 current_user=%q session_user=%q，须使用相同的应用身份，db/access.yaml 登录声明=%q", role, session, login))
	}
	if super || bypass {
		problems = append(problems, fmt.Sprintf(
			"连接角色 %s 是 superuser 或 BYPASSRLS——应用连接须使用低权限普通角色（NOSUPERUSER NOBYPASSRLS），迁移仍可用独立高权限角色执行",
			role))
	}
	if len(problems) > 0 {
		return errors.New("pgtx: schema " + schema + " 的运行角色校验未通过：\n  " + strings.Join(problems, "\n  "))
	}
	return nil
}

// Inspect the effective catalog, including indexes attached to each leaf.
// A partial, invalid, INCLUDE-only or expression key cannot cover all tenant
// lookups. A child outside the checked schema would escape its policy check.
func verifyTarget(ctx context.Context, db DB, schema, login string) ([]string, error) {
	var problems []string
	var role, session string
	var exists bool
	if err := db.QueryRow(ctx, `SELECT current_user::text, session_user::text,
		EXISTS (SELECT FROM pg_catalog.pg_namespace WHERE nspname=$1)`, schema).
		Scan(&role, &session, &exists); err != nil {
		return nil, fmt.Errorf("pgtx: 核验 %s 的连接身份: %w", schema, err)
	}
	if !exists {
		problems = append(problems, schema+"：schema 不存在，请检查迁移目标")
	}
	if role != session || (login != "" && role != login) {
		problems = append(problems, fmt.Sprintf("连接身份 current_user=%q session_user=%q，须使用相同的应用身份，db/access.yaml 登录声明=%q", role, session, login))
	}

	const query = `SELECT c.relname, a.atttypid='pg_catalog.text'::regtype,
		pg_catalog.format_type(a.atttypid,a.atttypmod), a.attnotnull,
		EXISTS (SELECT FROM pg_catalog.pg_index i
			JOIN pg_catalog.pg_class x ON x.oid=i.indexrelid
			JOIN pg_catalog.pg_am am ON am.oid=x.relam
			WHERE i.indrelid=c.oid AND i.indkey[0]=a.attnum AND am.amname='btree'
			AND i.indisvalid AND i.indisready AND i.indislive AND i.indpred IS NULL),
		ARRAY(SELECT child.oid::regclass::text FROM pg_catalog.pg_inherits h
			JOIN pg_catalog.pg_class child ON child.oid=h.inhrelid
			WHERE h.inhparent=c.oid AND (child.relnamespace<>c.relnamespace
				OR child.relkind NOT IN ('r','p')) ORDER BY 1)
	FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
	JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attname='tenant_id'
		AND a.attnum>0 AND NOT a.attisdropped
	WHERE n.nspname=$1 AND c.relkind IN ('r','p') ORDER BY c.relname`
	rows, err := db.Query(ctx, query, schema)
	if err != nil {
		return nil, fmt.Errorf("pgtx: 核验 %s 的租户列和索引: %w", schema, err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, typ string
		var text, notNull, indexed bool
		var outside []string
		if err := rows.Scan(&table, &text, &typ, &notNull, &indexed, &outside); err != nil {
			return nil, err
		}
		if !text || !notNull || !indexed {
			problems = append(problems, fmt.Sprintf("%s.%s：tenant_id 类型=%s NOT NULL=%t 有效前缀索引=%t，须为 text NOT NULL 且有以 tenant_id 开头的完整 B-tree 索引，请在 db/migrations 追加迁移", schema, table, typ, notNull, indexed))
		}
		for _, child := range outside {
			problems = append(problems, fmt.Sprintf("%s.%s：分区 %s 不在本 schema 的租户校验范围内，请在 db/migrations 追加迁移", schema, table, child))
		}
	}
	return problems, rows.Err()
}
