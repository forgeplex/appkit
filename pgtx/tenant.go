package pgtx

import (
	"context"
	"fmt"
	"strings"
)

// tenantGUC 是租户身份在事务里的落点：NewTenant 的 Do 在开启事务后
// set_config 落值（事务级，结束自动还原），RLS 策略经 appkit_current_tenant()
// 读它。名字带点是 Postgres 自定义 GUC 的要求；固定一个名字让策略 DDL
// 与 Transactor 的约定只有一处。
const tenantGUC = "app.tenant_id"

// tenantScopeGUC 是「读全部租户」模式的落点（值固定为 all）：与租户 GUC
// 分开——读全部的开关绝不能从租户值那条通道（令牌 tid）伸进来，否则一枚
// tid 取特殊值的令牌就是全库可读。
const tenantScopeGUC = "app.tenant_scope"

// 策略名固定：VerifyTenantRLS 按名点检，TenantPolicySQL 重复应用时按名先删。
const (
	policyIsolation = "tenant_isolation"
	policyReadAll   = "tenant_isolation_read_all"
)

// TenantScopeSQL 生成租户上下文函数的 DDL，落在域的基础迁移里（库函数是
// DDL 唯一事实源）。两个函数：
//
//   - appkit_read_all_tenants()：事务是否处于读全部模式（tx.WithReadAllTenants
//     → GUC app.tenant_scope=all）；
//   - appkit_current_tenant()：当前租户。GUC 缺失或为空时响亮报错而不是返回
//     NULL——NULL 会让策略静默匹配零行，「查询成功但什么都看不见」比错误更
//     危险。事务外的查询没有事务级 GUC，同样在这里被拦下：租户域的业务查询
//     必须经 NewTenant 的 Do。唯一的例外是读全部模式：无租户的系统级批处理
//     跨租户读是合法的，此时返回 NULL——读靠 read_all 策略放行，写入的
//     WITH CHECK 比对 NULL 恒不成立，仍被拒。
//
// CREATE OR REPLACE：升级 appkit 后在新迁移里再调一次即可刷新。
func TenantScopeSQL(schema string) string {
	return tenantScopeSQL(quoteIdent(schema) + ".")
}

// 两个上下文函数的名字与函数体。函数体是 $$ 之间的原文，也就是落进
// pg_proc.prosrc 的那段文本：VerifyTenantIsolation 按它比对目录里的定义——
// 函数被改成恒真/恒空，策略文本再规范也只是装饰。
//
// 已发布过的函数体必须永远留在 accepted* 列表里：域仓库的迁移是静态文本，
// 升级 appkit 不会重写已应用的函数。改函数体 = 往列表里追加新版本，绝不是
// 替换旧版本，否则存量域的严格校验会在升级那一刻集体变红。
const (
	fnCurrentTenant  = "appkit_current_tenant"
	fnReadAllTenants = "appkit_read_all_tenants"

	readAllTenantsBody = "\n" +
		"    SELECT coalesce(current_setting('" + tenantScopeGUC + "', true), '') = 'all'\n"

	currentTenantBody = "\n" +
		"DECLARE\n    v text := nullif(current_setting('" + tenantGUC + "', true), '');\n" +
		"BEGIN\n" +
		"    IF v IS NULL THEN\n" +
		"        IF coalesce(current_setting('" + tenantScopeGUC + "', true), '') = 'all' THEN\n" +
		"            RETURN NULL;\n" +
		"        END IF;\n" +
		"        RAISE EXCEPTION '" + tenantGUC + " 未设置——租户域的业务查询必须经 pgtx.NewTenant 的 Do，且 ctx 带租户身份（authn 从令牌 tid 焊入 callctx）'\n" +
		"            USING ERRCODE = '42501';\n" +
		"    END IF;\n" +
		"    RETURN v;\n" +
		"END;\n"
)

var (
	acceptedReadAllTenantsBodies = []string{readAllTenantsBody} // v0.9.0 起
	acceptedCurrentTenantBodies  = []string{currentTenantBody}  // v0.9.0 起
)

func tenantScopeSQL(prefix string) string {
	var b strings.Builder
	b.WriteString("-- 租户上下文函数：RLS 策略据此取当前租户与读全部模式（appkit pgtx.TenantScopeSQL 生成）。\n")
	fmt.Fprintf(&b, "CREATE OR REPLACE FUNCTION %s%s() RETURNS boolean\n", prefix, fnReadAllTenants)
	b.WriteString("LANGUAGE sql STABLE AS $$" + readAllTenantsBody + "$$;\n")
	fmt.Fprintf(&b, "CREATE OR REPLACE FUNCTION %s%s() RETURNS text\n", prefix, fnCurrentTenant)
	b.WriteString("LANGUAGE plpgsql STABLE AS $$" + currentTenantBody + "$$;\n")
	return b.String()
}

// TenantPolicySQL 生成一张租户业务表的行级安全策略 DDL，写在建表的同一
// 迁移文件里（与 COMMENT ON TABLE 同款纪律）。四件缺一不可：
//   - ENABLE：策略生效；
//   - FORCE：表主（通常就是应用角色）也被策略约束——没有它，RLS 对
//     owner 是装饰；
//   - tenant_isolation 策略：tenant_id 等于当前租户才可见、才可写
//     （WITH CHECK 拦住「把别家的 tenant_id 写进去」）；
//   - tenant_isolation_read_all 策略：只对 SELECT、只在读全部模式
//     （tx.WithReadAllTenants）放开全部行。同类策略取并集，所以写路径
//     不受它影响——写永远只能落当前租户。
//
// 策略里的函数调用包在标量子查询里（(SELECT f())）：planner 把它提成
// InitPlan，整条语句只求值一次；裸写 tenant_id = f() 时，凡是策略条件
// 落成逐行过滤的计划（全表扫描、按别的索引扫描）都会逐行调一次 plpgsql。
// 两种写法语义相同，旧写法的存量表不必为此补迁移，VerifyTenantIsolation
// 两种都认。
//
// 输出可重复应用（策略先 DROP IF EXISTS 再建）：升级 appkit 后在新迁移
// 里对每张租户表再调一次即可。迁移文件内要跨租户回填数据时，把本函数
// 的输出放在回填语句之后（同一文件内 DDL 顺序自控）。
func TenantPolicySQL(schema, table string) string {
	return tenantPolicySQL(quoteIdent(schema)+".", quoteIdent(table))
}

// EnsurePartitionRLSSQL 生成 `appkit_apply_tenant_rls(target_table regclass)` 函数，
// 供动态建分区（如 PG 18 日分区子表）复用框架单一事实源策略名与上下文函数，
// 不必在业务迁移里硬编码 `tenant_isolation` / `appkit_current_tenant()`。
func EnsurePartitionRLSSQL(schema string) string {
	return ensurePartitionRLSSQL(quoteIdent(schema) + ".")
}

func ensurePartitionRLSSQL(prefix string) string {
	var b strings.Builder
	b.WriteString("-- 动态分区表 RLS 同步函数（appkit pgtx.EnsurePartitionRLSSQL 生成）。\n")
	fmt.Fprintf(&b, "CREATE OR REPLACE FUNCTION %sappkit_apply_tenant_rls(target_table regclass) RETURNS void\n", prefix)
	b.WriteString("LANGUAGE plpgsql AS $$\n")
	b.WriteString("DECLARE\n")
	b.WriteString("    v_schema text;\n")
	b.WriteString("    v_table  text;\n")
	b.WriteString("BEGIN\n")
	b.WriteString("    SELECT n.nspname, c.relname INTO v_schema, v_table\n")
	b.WriteString("      FROM pg_class c\n")
	b.WriteString("      JOIN pg_namespace n ON n.oid = c.relnamespace\n")
	b.WriteString("     WHERE c.oid = target_table AND c.relkind IN ('r', 'p');\n")
	b.WriteString("    IF NOT FOUND THEN\n")
	b.WriteString("        RETURN;\n")
	b.WriteString("    END IF;\n")
	b.WriteString("    EXECUTE format('ALTER TABLE %I.%I ENABLE ROW LEVEL SECURITY', v_schema, v_table);\n")
	b.WriteString("    EXECUTE format('ALTER TABLE %I.%I FORCE ROW LEVEL SECURITY', v_schema, v_table);\n")
	fmt.Fprintf(&b, "    EXECUTE format('DROP POLICY IF EXISTS %s ON %%I.%%I', v_schema, v_table);\n", policyIsolation)
	fmt.Fprintf(&b, "    EXECUTE format('CREATE POLICY %s ON %%I.%%I USING (tenant_id = %sappkit_current_tenant()) WITH CHECK (tenant_id = %sappkit_current_tenant())', v_schema, v_table);\n", policyIsolation, prefix, prefix)
	fmt.Fprintf(&b, "    EXECUTE format('DROP POLICY IF EXISTS %s ON %%I.%%I', v_schema, v_table);\n", policyReadAll)
	fmt.Fprintf(&b, "    EXECUTE format('CREATE POLICY %s ON %%I.%%I FOR SELECT USING (%sappkit_read_all_tenants())', v_schema, v_table);\n", policyReadAll, prefix)
	b.WriteString("END;\n$$;\n")
	return b.String()
}

func tenantPolicySQL(prefix, table string) string {
	tbl := prefix + table
	var b strings.Builder
	b.WriteString("-- 行级安全：tenant_id 隔离（appkit pgtx.TenantPolicySQL 生成）。漏写 WHERE 也查不到别家的行。\n")
	b.WriteString("-- 可重复应用：升级 appkit 后在新迁移里再调一次即刷新策略。\n")
	fmt.Fprintf(&b, "ALTER TABLE %s ENABLE ROW LEVEL SECURITY;\n", tbl)
	fmt.Fprintf(&b, "ALTER TABLE %s FORCE ROW LEVEL SECURITY;\n", tbl)
	b.WriteString("-- 函数包在 (SELECT …) 里：整条语句只求值一次，而不是逐行调用。\n")
	fmt.Fprintf(&b, "DROP POLICY IF EXISTS %s ON %s;\n", policyIsolation, tbl)
	fmt.Fprintf(&b, "CREATE POLICY %s ON %s\n", policyIsolation, tbl)
	fmt.Fprintf(&b, "    USING (tenant_id = (SELECT %s%s()))\n", prefix, fnCurrentTenant)
	fmt.Fprintf(&b, "    WITH CHECK (tenant_id = (SELECT %s%s()));\n", prefix, fnCurrentTenant)
	b.WriteString("-- 读全部模式（tx.WithReadAllTenants）只放开 SELECT；写入仍走上面的策略，只能落当前租户。\n")
	fmt.Fprintf(&b, "DROP POLICY IF EXISTS %s ON %s;\n", policyReadAll, tbl)
	fmt.Fprintf(&b, "CREATE POLICY %s ON %s FOR SELECT\n", policyReadAll, tbl)
	fmt.Fprintf(&b, "    USING ((SELECT %s%s()));\n", prefix, fnReadAllTenants)
	return b.String()
}

// quoteIdent 校验并转义标识符：白名单先拦（防注入与怪名字），再用
// pgx 的 Identifier 转义成带引号的形式，双保险与 outbox 一致。
func quoteIdent(name string) string {
	if !schemaRe.MatchString(name) {
		panic(fmt.Sprintf("pgtx: 标识符 %q 不合法（须匹配 %s）——库函数只生成可预期形态的 DDL", name, schemaRe))
	}
	return "\"" + name + "\""
}

// VerifyTenantRLS 在 Setup 期校验租户域的行级隔离不是装饰。
//
// 这就是严格形态，与 VerifyTenantIsolation 等价（两个名字是同一校验的别名，
// 用哪个都行）。它逐项校验、一次报全：
//
//   - 覆盖面：schema 里每张表（普通表、分区表、物化视图）要么带 tenant_id 列
//     并挂全两条策略，要么是 appkit 的基础设施表，要么经 pgtx.TenantExempt
//     显式豁免——「忘了加列」与「故意不隔离」不再长得一样；
//   - 策略定义：命令、PERMISSIVE、TO PUBLIC、USING / WITH CHECK 的形态必须是
//     pgtx.TenantPolicySQL 的输出（v0.9.x 的 tenant_id = f() 与当前的
//     tenant_id = (SELECT f()) 两种写法都认，存量域不必补迁移）；
//   - 没有额外的宽策略：租户表上除框架两条外不得再有 PERMISSIVE 策略；
//   - 上下文函数：appkit_current_tenant() / appkit_read_all_tenants() 的定义
//     必须是 pgtx.TenantScopeSQL 的输出；
//   - 连接角色不得是 superuser/BYPASSRLS——这两类角色绕过 RLS，隔离对其
//     静默失效。
//
// 豁免清单经 opts 传入（pgtx.TenantExempt）。一个租户表都没有时是 no-op——
// 刚生成还没写业务表的域不受角色约束打搅。
//
// 语义变更（v0.19.0）：旧实现只按策略名点检、只看带 tenant_id 列的普通表，
// 「同名策略被改成恒真、旁边另挂一条 PERMISSIVE 策略、新增一张没有 tenant_id
// 的表」都放行；本函数现在三种都启动即拒。升级的域若有不带 tenant_id 的业务表，
// 须用 pgtx.TenantExempt 列出（appkit tenant-exempts 可生成候选清单）。
func VerifyTenantRLS(ctx context.Context, db DB, schema string, opts ...IsolationOption) error {
	return VerifyTenantIsolation(ctx, db, schema, opts...)
}
