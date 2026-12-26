package gen

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// DBColumn records a migrated column and its model field.
type DBColumn struct {
	Name, SQLType, GoName, GoType            string
	NotNull, PrimaryKey, HasDefault, IsArray bool
}

// DBTable describes a domain table in migration column order.
type DBTable struct {
	Schema, Name, GoName string
	Columns              []DBColumn
	HasTenantID          bool
}

// Keep literals and quoted names opaque to statement and column splitting.
var dbToken = regexp.MustCompile(`(?s)\s+|--[^\n]*|/\*.*?\*/|'(?:''|[^'])*'|"(?:""|[^"])*"|\$[a-zA-Z_0-9]*\$|[a-zA-Z_0-9]+|.`)

var dbTypes = map[string]string{
	"text": "string", "varchar": "string", "character varying": "string", "char": "string", "uuid": "string", "citext": "string",
	"bigint": "int64", "int8": "int64", "bigserial": "int64",
	"integer": "int", "int": "int", "int4": "int", "serial": "int", "smallint": "int", "int2": "int",
	"boolean": "bool", "bool": "bool",
	"timestamptz": "time.Time", "timestamp with time zone": "time.Time", "timestamp": "time.Time", "date": "time.Time",
	"numeric": "string", "decimal": "string", "jsonb": "json.RawMessage", "json": "json.RawMessage", "bytea": "[]byte",
	"double precision": "float64", "float8": "float64", "real": "float64", "float4": "float64",
}

// ParseMigrationTables applies the supported table DDL in filename order.
func ParseMigrationTables(domain string, migrations map[string][]byte) ([]DBTable, error) {
	tables := map[string]*DBTable{}
	unquote := func(s string) string { return strings.ReplaceAll(strings.Trim(s, `"`), `""`, `"`) }
	for _, file := range slices.Sorted(maps.Keys(migrations)) {
		src := string(migrations[file])
		var stmt []string
		for src != "" || len(stmt) > 0 {
			token := ";"
			if src != "" {
				token = dbToken.FindString(src)
				src = src[len(token):]
				if strings.TrimSpace(token) == "" || strings.HasPrefix(token, "--") || strings.HasPrefix(token, "/*") {
					continue
				}
				if strings.HasPrefix(token, "$") && len(token) > 1 {
					_, rest, ok := strings.Cut(src, token)
					if !ok {
						return nil, fmt.Errorf("%s: unterminated %s", file, token)
					}
					src = rest
					token = "''"
				}
				if token[0] != '"' {
					token = strings.ToLower(token)
				}
			}
			if token != ";" {
				stmt = append(stmt, token)
				continue
			}
			words := stmt
			stmt = nil
			if len(words) < 3 || words[1] != "table" {
				continue
			}
			op := words[0]
			if op != "create" && op != "alter" && op != "drop" {
				continue
			}
			words = words[2:]
			take := func(prefix ...string) bool {
				if len(words) < len(prefix) || !slices.Equal(words[:len(prefix)], prefix) {
					return false
				}
				words = words[len(prefix):]
				return true
			}
			conditional := take("if", "not", "exists") || take("if", "exists")
			if len(words) == 0 {
				return nil, fmt.Errorf("%s: missing table name", file)
			}
			schema, name := domain, unquote(words[0])
			words = words[1:]
			if len(words) >= 2 && words[0] == "." {
				schema, name = name, unquote(words[1])
				words = words[2:]
			}
			if schema != domain || strings.HasPrefix(name, "appkit_") {
				continue
			}
			switch name {
			case "outbox", "inbox", "idempotency_keys", "audit_log", "schema_migrations", "retention_state", "retention_runs":
				continue
			}
			t := tables[name]
			switch op {
			case "drop":
				delete(tables, name)
				continue
			case "create":
				if conditional && t != nil {
					continue
				}
				if take("partition", "of") {
					continue
				}
				if !take("(") || len(words) == 0 {
					return nil, fmt.Errorf("%s: invalid CREATE TABLE %s", file, name)
				}
				closeIdx, depth := -1, 1
				for i, w := range words {
					switch w {
					case "(":
						depth++
					case ")":
						depth--
						if depth == 0 {
							closeIdx = i
						}
					}
					if closeIdx >= 0 {
						break
					}
				}
				if closeIdx < 0 {
					return nil, fmt.Errorf("%s: invalid CREATE TABLE %s", file, name)
				}
				words = words[:closeIdx]
				entity := name
				switch {
				case strings.HasSuffix(name, "ies"):
					entity = strings.TrimSuffix(name, "ies") + "y"
				case strings.HasSuffix(name, "statuses"), strings.HasSuffix(name, "xes"), strings.HasSuffix(name, "sses"), strings.HasSuffix(name, "ches"), strings.HasSuffix(name, "shes"):
					entity = strings.TrimSuffix(name, "es")
				case strings.HasSuffix(name, "ss"), strings.HasSuffix(name, "us"), strings.HasSuffix(name, "is"), strings.HasSuffix(name, "news"):
				default:
					entity = strings.TrimSuffix(name, "s")
				}
				t = &DBTable{Schema: schema, Name: name, GoName: camel(entity)}
				tables[name] = t
			case "alter":
				if t == nil {
					continue
				}
			}
			var keys []string
			for len(words) > 0 {
				// Split only at commas outside type modifiers, expressions and key lists.
				end, depth := 0, 0
				for end < len(words) {
					w := words[end]
					if w == "," && depth == 0 {
						break
					}
					switch w {
					case "(", "[":
						depth++
					case ")", "]":
						depth--
					}
					end++
				}
				if depth != 0 || end == 0 {
					return nil, fmt.Errorf("%s: malformed definition in %s", file, name)
				}
				rest := words[min(end+1, len(words)):]
				words = words[:end]
				if op == "alter" {
					if take("drop", "column") {
						take("if", "exists")
						if len(words) > 0 {
							t.Columns = slices.DeleteFunc(t.Columns, func(c DBColumn) bool { return c.Name == unquote(words[0]) })
						}
						words = rest
						continue
					}
					if take("rename", "column") {
						if len(words) >= 3 && words[1] == "to" {
							oldName, newName := unquote(words[0]), unquote(words[2])
							for i := range t.Columns {
								if t.Columns[i].Name == oldName {
									t.Columns[i].Name = newName
									t.Columns[i].GoName = camel(newName)
									break
								}
							}
						}
						words = rest
						continue
					}
					if take("alter", "column") || take("alter") {
						if len(words) >= 2 {
							colName := unquote(words[0])
							words = words[1:]
							idx := slices.IndexFunc(t.Columns, func(c DBColumn) bool { return c.Name == colName })
							if idx >= 0 {
								switch {
								case take("set", "data", "type") || take("type"):
									if len(words) > 0 {
										sqlType, isArr, _ := parseSQLColumnType(words)
										t.Columns[idx].SQLType = sqlType
										t.Columns[idx].IsArray = isArr
									}
								case take("set", "not", "null"):
									t.Columns[idx].NotNull = true
								case take("drop", "not", "null"):
									t.Columns[idx].NotNull = false
								case take("set", "default"):
									t.Columns[idx].HasDefault = true
								case take("drop", "default"):
									t.Columns[idx].HasDefault = false
								}
							}
						}
						words = rest
						continue
					}
					if !take("add", "column") {
						words = rest
						continue
					}
					take("if", "not", "exists")
				}
				if len(words) >= 2 && words[0] == "constraint" {
					words = words[2:]
				}
				if take("primary", "key", "(") {
					for _, w := range words {
						if w == ")" {
							break
						}
						if w != "," {
							keys = append(keys, unquote(w))
						}
					}
				} else if !take("unique") && !take("foreign") && !take("check") && !take("exclude") {
					if len(words) < 2 {
						return nil, fmt.Errorf("%s: invalid column in %s", file, name)
					}
					col := unquote(words[0])
					sqlType, isArr, remaining := parseSQLColumnType(words[1:])
					c := DBColumn{Name: col, GoName: camel(col), SQLType: sqlType, IsArray: isArr}
					words = remaining
					for len(words) > 0 {
						switch {
						case take("("):
							depth++
						case take(")"):
							depth--
						case depth == 0 && take("not", "null"):
							c.NotNull = true
						case depth == 0 && take("primary", "key"):
							c.PrimaryKey = true
						case depth == 0 && (take("default") || take("generated")):
							c.HasDefault = true
						default:
							words = words[1:]
						}
					}
					if c.SQLType == "serial" || c.SQLType == "bigserial" {
						c.HasDefault, c.NotNull = true, true
					}
					if !slices.ContainsFunc(t.Columns, func(existing DBColumn) bool { return existing.Name == col }) {
						t.Columns = append(t.Columns, c)
					}
				}
				words = rest
			}
			for i, c := range t.Columns {
				if slices.Contains(keys, c.Name) {
					t.Columns[i].PrimaryKey = true
				}
			}
		}
	}
	var result []DBTable
	for _, name := range slices.Sorted(maps.Keys(tables)) {
		t := tables[name]
		for i := range t.Columns {
			c := &t.Columns[i]
			t.HasTenantID = t.HasTenantID || c.Name == "tenant_id"
			c.NotNull = c.NotNull || c.PrimaryKey
			baseGoType := dbTypes[c.SQLType]
			if c.IsArray {
				if baseGoType == "" {
					return nil, fmt.Errorf("unsupported array element type %q on %s.%s", c.SQLType, t.Name, c.Name)
				}
				c.GoType = "[]" + baseGoType
			} else {
				if baseGoType == "" {
					baseGoType = "string"
				}
				c.GoType = baseGoType
			}
			if !c.NotNull && !strings.HasPrefix(c.GoType, "[]") && c.GoType != "json.RawMessage" {
				c.GoType = "*" + c.GoType
			}
		}
		result = append(result, *t)
	}
	return result, nil
}

// parseSQLColumnType parses a SQL column type (including multi-word types,
// optional type modifiers like varchar(64), and [] / ARRAY suffixes) and returns
// the normalized base SQL type, whether it is an array, and remaining tokens.
func parseSQLColumnType(words []string) (sqlType string, isArray bool, rest []string) {
	if len(words) == 0 {
		return "", false, nil
	}
	sqlType = words[0]
	words = words[1:]
	take := func(prefix ...string) bool {
		if len(words) < len(prefix) || !slices.Equal(words[:len(prefix)], prefix) {
			return false
		}
		words = words[len(prefix):]
		return true
	}
	skipParens := func() {
		if !take("(") {
			return
		}
		depth := 1
		for len(words) > 0 && depth > 0 {
			switch words[0] {
			case "(":
				depth++
			case ")":
				depth--
			}
			words = words[1:]
		}
	}
	switch {
	case sqlType == "character" && take("varying"):
		sqlType = "character varying"
		skipParens()
	case sqlType == "double" && take("precision"):
		sqlType = "double precision"
	case sqlType == "timestamp":
		skipParens()
		if take("with", "time", "zone") {
			sqlType = "timestamp with time zone"
		} else if take("without", "time", "zone") {
			sqlType = "timestamp"
		}
	default:
		skipParens()
	}
	for {
		if take("[") {
			for len(words) > 0 && words[0] != "]" {
				words = words[1:]
			}
			take("]")
			isArray = true
			continue
		}
		if take("array") {
			isArray = true
			continue
		}
		break
	}
	return sqlType, isArray, words
}

// RenderDBModelAndInfra renders domain entities, transaction dependencies and sqlc queries.
func RenderDBModelAndInfra(modulePath, domain string, tenant bool, tables []DBTable) (map[string][]byte, error) {
	files := map[string][]byte{}
	if len(tables) == 0 {
		return files, nil
	}
	var model, deps, crud strings.Builder
	model.WriteString(header + "package model\n")
	var usesJSON, usesTime bool
	for _, t := range tables {
		for _, c := range t.Columns {
			base := strings.TrimPrefix(strings.TrimPrefix(c.GoType, "*"), "[]")
			usesJSON = usesJSON || base == "json.RawMessage"
			usesTime = usesTime || base == "time.Time"
		}
	}
	if usesJSON {
		model.WriteString("import \"encoding/json\"\n")
	}
	if usesTime {
		model.WriteString("import \"time\"\n")
	}
	var repos, scopeFields strings.Builder
	crud.WriteString("-- Code generated by appkit gen. DO NOT EDIT.\n")
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	hasCRUD := false
	for _, t := range tables {
		fmt.Fprintf(&model, "type %s struct {\n", t.GoName)
		keys, hasIDPK, hasTenantPK := 0, false, false
		idGoType := "string"
		for _, c := range t.Columns {
			fmt.Fprintf(&model, "%s %s\n", c.GoName, c.GoType)
			if c.PrimaryKey {
				keys++
				if c.Name == "id" {
					hasIDPK = true
					idGoType = c.GoType
				}
				if c.Name == "tenant_id" {
					hasTenantPK = true
				}
			}
		}
		fmt.Fprintf(&model, "}\n\ntype New%s struct {\n", t.GoName)
		var cols, args []string
		for _, c := range t.Columns {
			if c.HasDefault {
				continue
			}
			fmt.Fprintf(&model, "%s %s\n", c.GoName, c.GoType)
			cols = append(cols, quote(c.Name))
			args = append(args, fmt.Sprintf("$%d", len(cols)))
		}
		model.WriteString("}\n\n")
		// Support single-column PK (id) and AppKit tenant composite PK (tenant_id, id).
		singleID := keys == 1 && hasIDPK
		tenantID := keys == 2 && hasIDPK && hasTenantPK
		if !singleID && !tenantID {
			continue
		}
		hasCRUD = true
		schema := t.Schema
		if schema == "" {
			schema = domain
		}
		table := quote(schema) + "." + quote(t.Name)
		scoped := (tenant && t.HasTenantID) || tenantID
		where := "id = $1"
		keySig := fmt.Sprintf("id %s", idGoType)
		if scoped {
			where += " AND tenant_id = $2"
			keySig = fmt.Sprintf("id %s, tenantID string", idGoType)
		}
		values := "DEFAULT VALUES"
		if len(cols) > 0 {
			values = "(" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(args, ", ") + ")"
		}
		fmt.Fprintf(&crud, "\n-- name: AutoGet%sByID :one\nSELECT * FROM %s WHERE %s;\n", t.GoName, table, where)
		fmt.Fprintf(&crud, "\n-- name: AutoCreate%s :one\nINSERT INTO %s %s RETURNING *;\n", t.GoName, table, values)
		fmt.Fprintf(&crud, "\n-- name: AutoDelete%s :exec\nDELETE FROM %s WHERE %s;\n", t.GoName, table, where)

		fmt.Fprintf(&repos, `type %[1]sRepo interface {
	GetByID(ctx context.Context, %[2]s) (model.%[1]s, error)
	Create(ctx context.Context, in model.New%[1]s) (model.%[1]s, error)
	Delete(ctx context.Context, %[2]s) error
}

`, t.GoName, keySig)
		fmt.Fprintf(&scopeFields, "\t%s %sRepo\n", t.GoName, t.GoName)
	}
	deps.WriteString(header + "package infra\n\nimport (\n")
	if hasCRUD {
		deps.WriteString("\t\"context\"\n")
	}
	deps.WriteString("\t\"time\"\n\n")
	if hasCRUD {
		fmt.Fprintf(&deps, "\t%q\n", modulePath+"/gen/model")
	}
	deps.WriteString("\t\"github.com/forgeplex/appkit/pgtx\"\n\t\"github.com/forgeplex/appkit/tx\"\n)\n\n")
	deps.WriteString(repos.String())
	deps.WriteString("type Deps struct {\n\tTx tx.Transactor\n\tNow func() time.Time\n\tNewID func() string\n")
	deps.WriteString(scopeFields.String())
	deps.WriteString("}\n\n// TxScope is valid only within the current write transaction.\ntype TxScope struct {\n\tWriter *pgtx.Writer\n")
	deps.WriteString(scopeFields.String())
	deps.WriteString("}\n")
	for path, src := range map[string]string{"gen/model/model.gen.go": model.String(), "gen/infra/deps.gen.go": deps.String()} {
		data, err := formatGo(path, []byte(src))
		if err != nil {
			return nil, err
		}
		files[path] = data
	}
	files["gen/infra/crud.gen.sql"] = []byte(crud.String())
	return files, nil
}
