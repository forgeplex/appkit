package archcheck

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/schemadoc"
	"github.com/forgeplex/appkit/internal/tenantplan"
)

// Only infer facts from conventional, literal migration statements. The
// effective catalog (including inherited columns and partition indexes) is
// checked again by pgtx at startup. No SQL is executed by appkit check.
type tenantDDL struct {
	shared   []string
	children []tenantplan.ChildTable
	schema   string
	tables   map[string]*tenantTable
}

type tenantTable struct {
	at                    Violation
	typ                   string
	notNull, key, pending bool
	indexes               map[string]bool
}

const ddlName = `(?:([a-z_][a-z_0-9]*)\.)?([a-z_][a-z_0-9]*)\b`

var (
	ddlLiteral        = regexp.MustCompile(`'(?:''|[^'])*'`)
	ddlQuotedName     = regexp.MustCompile(`"([a-z_][a-z_0-9]*)"`)
	createTenantTable = regexp.MustCompile(`^create (?:unlogged )?table (?:if not exists )?` + ddlName + `(.*)$`)
	alterTenantTable  = regexp.MustCompile(`^alter table (?:if exists )?(?:only )?` + ddlName + ` (.*)$`)
	dropTenantTable   = regexp.MustCompile(`^drop table (?:if exists )?` + ddlName)
	createTenantIndex = regexp.MustCompile(`^create (?:unique )?index (?:if not exists )?(?:([a-z_][a-z_0-9]*) )?on (?:only )?` + ddlName + `(.*)$`)
	dropTenantIndex   = regexp.MustCompile(`^drop index (?:if exists )?` + ddlName)
	tenantIndexKey    = regexp.MustCompile(`^ *(?:using btree *)?\( *tenant_id *(?:asc *|desc *)?(?:nulls (?:first|last) *)?[,)]`)
	tenantConstraint  = regexp.MustCompile(`^(?:constraint [a-z_0-9]+ )?(primary key|unique) *\(([^)]*)\)`)
	tenantType        = regexp.MustCompile(`^tenant_id (?:pg_catalog\.)?([a-z_0-9.]+(?:\[\])?)`)
	tenantColumnAlter = regexp.MustCompile(`^alter (?:column )?tenant_id (.*)$`)
)

func (d *tenantDDL) observe(file string, stmt sqlStmt, advice *[]Violation) {
	at := Violation{File: file, Line: stmt.line}
	pending := func() {
		at.Msg = "租户表或分区结构待验证，请在隔离数据库应用迁移并使用实际应用角色核验"
		*advice = append(*advice, at)
	}
	q := strings.Join(strings.Fields(strings.ToLower(ddlQuotedName.ReplaceAllString(ddlLiteral.ReplaceAllString(stmt.cleaned, "''"), "$1"))), " ")
	ours := func(schema string) bool { return schema == "" || schema == d.schema }
	switch {
	case strings.HasPrefix(q, "do "), strings.HasPrefix(q, "call "):
		pending()
	case strings.HasPrefix(q, "create table "), strings.HasPrefix(q, "create unlogged table "):
		m := createTenantTable.FindStringSubmatch(q)
		if m == nil || !ours(m[1]) {
			pending()
			return
		}
		body := strings.TrimSpace(m[3])
		if !strings.HasPrefix(body, "(") || strings.Contains(body, " inherits ") ||
			strings.Contains(body, " like ") || strings.HasPrefix(body, "(like ") ||
			strings.ContainsAny(body, "$\"") {
			pending()
			return
		}
		t := &tenantTable{at: at, indexes: map[string]bool{}}
		d.tables[m[2]] = t
		// Split only the outer column list. Ignore commas in defaults,
		// nested calls, type modifiers and multi-column keys.
		start, depth := 1, 0
		for i, c := range body {
			switch c {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					t.column(strings.TrimSpace(body[start:i]))
					return
				}
			case ',':
				if depth == 1 {
					t.column(strings.TrimSpace(body[start:i]))
					start = i + 1
				}
			}
		}
		t.pending = true
	case alterTenantTable.MatchString(q):
		m := alterTenantTable.FindStringSubmatch(q)
		t := d.tables[m[2]]
		if !ours(m[1]) || t == nil {
			if strings.Contains(q, "tenant_id") {
				pending()
			}
			return
		}
		a := m[3]
		switch {
		case strings.HasPrefix(a, "add "):
			a = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(a, "add "), "column "), "if not exists ")
			t.column(a)
		case tenantColumnAlter.MatchString(a):
			change := tenantColumnAlter.FindStringSubmatch(a)[1]
			switch change {
			case "set not null":
				t.notNull = true
			case "drop not null":
				t.notNull = false
			default:
				if strings.HasPrefix(change, "type ") || strings.HasPrefix(change, "set data type ") {
					t.typ = strings.Fields(strings.TrimPrefix(strings.TrimPrefix(change, "set data "), "type "))[0]
				} else {
					t.pending = true
				}
			}
		case strings.HasPrefix(a, "drop column tenant_id"):
			t.typ = ""
		case strings.HasPrefix(a, "rename "), strings.HasPrefix(a, "drop constraint "), strings.Contains(a, "attach partition"):
			t.pending = true
		}
	case createTenantIndex.MatchString(q):
		m := createTenantIndex.FindStringSubmatch(q)
		if t := d.tables[m[3]]; t != nil && ours(m[2]) && tenantIndexKey.MatchString(m[4]) && !strings.Contains(m[4], " where ") {
			t.indexes[m[1]] = true
		}
	case dropTenantIndex.MatchString(q):
		m := dropTenantIndex.FindStringSubmatch(q)
		if ours(m[1]) {
			for _, t := range d.tables {
				delete(t.indexes, m[2])
			}
		}
	case dropTenantTable.MatchString(q):
		m := dropTenantTable.FindStringSubmatch(q)
		if ours(m[1]) {
			delete(d.tables, m[2])
		}
	}
}

func (t *tenantTable) column(col string) {
	if m := tenantType.FindStringSubmatch(col); m != nil {
		t.typ = m[1]
		words := " " + strings.Join(topLevelSQLWords(col), " ") + " "
		primary := strings.Contains(words, " PRIMARY KEY ")
		t.notNull = t.notNull || primary || strings.Contains(words, " NOT NULL ")
		t.key = t.key || primary || strings.Contains(words, " UNIQUE ")
	} else if m := tenantConstraint.FindStringSubmatch(col); m != nil {
		keys := strings.Split(strings.ReplaceAll(m[2], " ", ""), ",")
		t.notNull = t.notNull || m[1] == "primary key" && slices.Contains(keys, "tenant_id")
		t.key = t.key || keys[0] == "tenant_id"
	}
}

func (d *tenantDDL) check(advice *[]Violation) []Violation {
	var vs []Violation
	for _, name := range slices.Sorted(maps.Keys(d.tables)) {
		t := d.tables[name]
		at := t.at
		if slices.ContainsFunc(d.children, func(c tenantplan.ChildTable) bool { return c.Table == name }) {
			if t.typ != "" {
				at.Msg = fmt.Sprintf("%s.%s 有 tenant_id，不能声明为间接归属", d.schema, name)
				vs = append(vs, at)
			}
			continue
		}
		if slices.Contains(d.shared, name) {
			if t.typ != "" {
				at.Msg = fmt.Sprintf("%s.%s 包含 tenant_id，禁止声明为共享表", d.schema, name)
				vs = append(vs, at)
			}
			continue
		}
		if t.pending {
			at.Msg = fmt.Sprintf("%s.%s 的列或约束变更待验证，请在隔离数据库核验最终结构", d.schema, name)
			*advice = append(*advice, at)
			continue
		}
		if t.typ == "" && (schemadoc.Table{Name: name}).Framework() {
			// Only the catalog verifier can confirm the framework table's shape.
			continue
		}
		indexed := t.key || len(t.indexes) > 0
		if t.typ != "text" || !t.notNull || !indexed {
			at.Msg = fmt.Sprintf("%s.%s：tenant_id 类型=%q NOT NULL=%t 前缀索引=%t，须为 text NOT NULL 且有以 tenant_id 开头的完整 B-tree 索引，请在 db/migrations 追加迁移", d.schema, name, t.typ, t.notNull, indexed)
			vs = append(vs, at)
		}
	}
	return vs
}
