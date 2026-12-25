package viz

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func discoverSharedEvents(root string, eventMap map[string]EventTopicSpec, constLookup map[string]string) {
	fset := token.NewFileSet()
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := d.Name()
			if strings.HasPrefix(n, ".") || n == "node_modules" || n == "vendor" || n == "appkit-viz" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		if !strings.Contains(path, "eventsv1") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i >= len(vs.Values) || !strings.HasPrefix(name.Name, "Topic") {
						continue
					}
					if bl, ok := vs.Values[i].(*ast.BasicLit); ok && bl.Kind == token.STRING {
						if unq, err := strconv.Unquote(bl.Value); err == nil {
							constLookup[f.Name.Name+"."+name.Name] = unq
							if !strings.HasSuffix(unq, ".") {
								eventMap[unq] = EventTopicSpec{
									Topic:      unq,
									ConstName:  f.Name.Name + "." + name.Name,
									SourceFile: rel,
								}
							}
						}
					}
				}
			}
		}
		return nil
	})
}

func discoverContracts(root string, out map[string]*ContractSpec) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := d.Name()
			if strings.HasPrefix(n, ".") || n == "node_modules" || n == "vendor" || n == "appkit-viz" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "contract.yaml" {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		spec := parseContractYAML(path, rel)
		if spec.Package != "" {
			out[spec.Package] = &spec
		}
		return nil
	})
}

var inlineFieldRe = regexp.MustCompile(`^\-\s*\{\s*(.+?)\s*\}$`)

func parseContractYAML(path, rel string) ContractSpec {
	spec := ContractSpec{RelPath: rel}
	data, err := os.ReadFile(path)
	if err != nil {
		return spec
	}
	section := ""
	subSection := ""
	var curType *ContractType
	var curMethod *ContractMethod

	flushType := func() {
		if curType != nil {
			spec.Types = append(spec.Types, *curType)
			curType = nil
		}
	}
	flushMethod := func() {
		if curMethod != nil {
			spec.Methods = append(spec.Methods, *curMethod)
			curMethod = nil
		}
	}

	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		rawLine := scanner.Text()
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(rawLine) - len(strings.TrimLeft(rawLine, " "))

		if indent == 0 {
			flushType()
			flushMethod()
			subSection = ""
			k, v, ok := strings.Cut(trimmed, ":")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			switch k {
			case "package":
				spec.Package = v
				spec.ID = v
			case "system":
				spec.System = v
			case "types":
				section = "types"
			case "methods":
				section = "methods"
			default:
				section = ""
			}
			continue
		}

		if section == "types" {
			if indent == 2 && strings.HasPrefix(trimmed, "- name:") {
				flushType()
				subSection = ""
				val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "- name:")), `"'`)
				curType = &ContractType{Name: val}
			} else if curType != nil {
				if indent == 4 {
					k, v, _ := strings.Cut(trimmed, ":")
					k = strings.TrimSpace(k)
					v = strings.Trim(strings.TrimSpace(v), `"'`)
					switch k {
					case "doc":
						curType.Doc = v
					case "fields":
						subSection = "fields"
					}
				} else if indent >= 6 && subSection == "fields" {
					if f, ok := parseInlineField(trimmed); ok {
						curType.Fields = append(curType.Fields, f)
					}
				}
			}
		} else if section == "methods" {
			if indent == 2 && strings.HasPrefix(trimmed, "- name:") {
				flushMethod()
				subSection = ""
				val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "- name:")), `"'`)
				curMethod = &ContractMethod{Name: val}
			} else if curMethod != nil {
				if indent == 4 {
					k, v, _ := strings.Cut(trimmed, ":")
					k = strings.TrimSpace(k)
					v = strings.Trim(strings.TrimSpace(v), `"'`)
					switch k {
					case "path":
						curMethod.Path = v
					case "doc":
						curMethod.Doc = v
					case "idempotent":
						curMethod.Idempotent = (v == "true")
					case "request":
						subSection = "request"
					case "response":
						subSection = "response"
					}
				} else if indent >= 6 && (subSection == "request" || subSection == "response") {
					if f, ok := parseInlineField(trimmed); ok {
						if subSection == "request" {
							curMethod.Request = append(curMethod.Request, f)
						} else {
							curMethod.Response = append(curMethod.Response, f)
						}
					}
				}
			}
		}
	}
	flushType()
	flushMethod()
	return spec
}

func parseInlineField(line string) (ContractField, bool) {
	m := inlineFieldRe.FindStringSubmatch(line)
	if len(m) < 2 {
		return ContractField{}, false
	}
	var f ContractField
	for _, p := range strings.Split(m[1], ",") {
		k, v, ok := strings.Cut(p, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "name":
			f.Name = v
		case "type":
			f.Type = v
		case "required":
			f.Required = (v == "true")
		}
	}
	return f, f.Name != ""
}

func scanRepoSchema(repoDir string, repo *RepoInfo) {
	migs, tables, qfiles := scanSchemaDir(repoDir, repo.Domain)
	repo.Migrations = migs
	repo.Tables = tables
	if len(repo.QueryFiles) == 0 {
		repo.QueryFiles = qfiles
	}
}

func scanSchemaDir(repoDir, defaultSchema string) ([]MigrationFile, []TableInfo, []string) {
	var migrations []MigrationFile
	var queryFiles []string

	if entries, err := os.ReadDir(filepath.Join(repoDir, "db", "queries")); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
				queryFiles = append(queryFiles, e.Name())
			}
		}
		sort.Strings(queryFiles)
	}

	migDir := filepath.Join(repoDir, "db", "migrations")
	var migSQL strings.Builder
	if entries, err := os.ReadDir(migDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			info, _ := e.Info()
			var sz int64
			if info != nil {
				sz = info.Size()
			}
			seq := strings.Split(e.Name(), "_")[0]
			migrations = append(migrations, MigrationFile{
				Name: e.Name(),
				Seq:  seq,
				Size: sz,
			})
		}
		sort.Slice(migrations, func(i, j int) bool {
			return migrations[i].Name < migrations[j].Name
		})
		for _, m := range migrations {
			if b, err := os.ReadFile(filepath.Join(migDir, m.Name)); err == nil {
				migSQL.Write(b)
				migSQL.WriteString("\n;\n")
			}
		}
	}

	return migrations, parseSQLTables(migSQL.String(), defaultSchema, "db/migrations"), queryFiles
}

// Keep quotes until lookup. PostgreSQL folds unquoted identifiers, while
// quoted names (including identifiers passed to format with %I) are exact.
const (
	simpleSQLName   = `(?:"\w+"|\w+)`
	sqlSchemaPrefix = `(?:(` + simpleSQLName + `)\.)?`
	sqlRelation     = sqlSchemaPrefix + `(` + simpleSQLName + `)`
)

func sqlName(raw string) string {
	if strings.HasPrefix(raw, `"`) {
		return strings.Trim(raw, `"`)
	}
	return strings.ToLower(raw)
}

var (
	createTableHeadRe = regexp.MustCompile(`(?is)^CREATE\s+(?:UNLOGGED\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?` + sqlRelation + `\s*`)
	partitionOfRe     = regexp.MustCompile(`(?is)^PARTITION\s+OF\s+` + sqlRelation)
	partitionByRe     = regexp.MustCompile(`(?is)PARTITION\s+BY\s+(RANGE|LIST|HASH)\s*\(([^)]+)\)`)
	alterAddColRe     = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?` + sqlRelation + `\s+ADD\s+(?:COLUMN\s+)?(?:IF\s+NOT\s+EXISTS\s+)?(` + simpleSQLName + `)\s+(.+)$`)
	createIndexRe     = regexp.MustCompile(`(?is)^CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?\S+\s+ON\s+(?:ONLY\s+)?` + sqlRelation)
	fkInlineRe        = regexp.MustCompile(`(?i)REFERENCES\s+(?:"?[a-zA-Z0-9_]+"?\.)?"?([a-zA-Z0-9_]+)"?(?:\s*\("?([a-zA-Z0-9_]+)"?\))?`)
	alterFKRe         = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+(?:ONLY\s+)?` + sqlRelation + `\s+ADD\s+CONSTRAINT\s+\S+\s+FOREIGN\s+KEY\s*\("?([a-zA-Z0-9_]+)"?\)\s+REFERENCES\s+(?:"?[a-zA-Z0-9_]+"?\.)?"?([a-zA-Z0-9_]+)"?\s*\("?([a-zA-Z0-9_]+)"?\)`)
)

// splitSQLStatements splits PostgreSQL scripts into top-level statements while respecting
// quoted strings and identifiers, dollar-quoted blocks, and nested comments.
func splitSQLStatements(src string) []string {
	var stmts []string
	var cur strings.Builder
	n := len(src)
	i := 0
	for i < n {
		ch := src[i]
		// Line comment --
		if ch == '-' && i+1 < n && src[i+1] == '-' {
			for i < n && src[i] != '\n' {
				i++
			}
			cur.WriteByte('\n')
			continue
		}
		// PostgreSQL block comments can nest.
		if strings.HasPrefix(src[i:], "/*") {
			i += 2
			for depth := 1; depth > 0 && i < n; {
				switch {
				case strings.HasPrefix(src[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(src[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
			}
			cur.WriteByte(' ')
			continue
		}
		if ch == '\'' || ch == '"' {
			start := i
			escape := ch == '\'' && i > 0 && (src[i-1] == 'e' || src[i-1] == 'E')
			i++
			for i < n {
				if escape && src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
				if src[i-1] == ch {
					if i == n || src[i] != ch {
						break
					}
					i++ // doubled quote
				}
			}
			cur.WriteString(src[start:i])
			continue
		}
		// Dollar-quoted string ($tag$...$tag$)
		if ch == '$' {
			tagEnd := i + 1
			for tagEnd < n && (src[tagEnd] == '_' || (src[tagEnd] >= 'a' && src[tagEnd] <= 'z') || (src[tagEnd] >= 'A' && src[tagEnd] <= 'Z') || (src[tagEnd] >= '0' && src[tagEnd] <= '9')) {
				tagEnd++
			}
			if tagEnd < n && src[tagEnd] == '$' {
				tag := src[i : tagEnd+1]
				endIdx := strings.Index(src[tagEnd+1:], tag)
				if endIdx >= 0 {
					// DO executes at migration time. Keep its complete body for the
					// constrained RLS grammar. Function bodies stay opaque.
					if strings.EqualFold(strings.TrimSpace(cur.String()), "DO") {
						cur.WriteString(src[i : tagEnd+1+endIdx+len(tag)])
					} else {
						cur.WriteString("$$...$$")
					}
					i = tagEnd + 1 + endIdx + len(tag)
					continue
				}
			}
		}
		if ch == ';' {
			s := strings.TrimSpace(cur.String())
			if s != "" {
				stmts = append(stmts, s)
			}
			cur.Reset()
			i++
			continue
		}
		cur.WriteByte(ch)
		i++
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		stmts = append(stmts, s)
	}
	return stmts
}

// extractParenBody extracts the balanced (...) body starting at the first '(' in s, returning (body, remainder, ok).
func extractParenBody(s string) (string, string, bool) {
	openIdx := strings.IndexByte(s, '(')
	if openIdx < 0 {
		return "", s, false
	}
	depth := 0
	inSingle := false
	for i := openIdx; i < len(s); i++ {
		c := s[i]
		if inSingle {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[openIdx+1 : i], strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", s, false
}

// splitTopLevelComma splits a CREATE TABLE (...) body on commas at parenthesis depth 0.
func splitTopLevelComma(body string) []string {
	var parts []string
	depth := 0
	inSingle := false
	start := 0
	for i := 0; i < len(body); i++ {
		c := body[i]
		if inSingle {
			if c == '\'' {
				if i+1 < len(body) && body[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				if p := strings.TrimSpace(body[start:i]); p != "" {
					parts = append(parts, p)
				}
				start = i + 1
			}
		}
	}
	if p := strings.TrimSpace(body[start:]); p != "" {
		parts = append(parts, p)
	}
	return parts
}

func parseSQLTables(sqlText, defaultSchema, source string) []TableInfo {
	tableMap := map[string]*TableInfo{}
	key := func(schema, table string) string {
		if schema == "" {
			schema = defaultSchema
		}
		return sqlName(schema) + "." + sqlName(table)
	}
	lookup := func(schema, table string) *TableInfo { return tableMap[key(schema, table)] }
	var order []string
	partitionCounts := map[string]int{}

	stmts := splitSQLStatements(sqlText)
	for _, stmt := range stmts {
		// 1. CREATE TABLE ...
		if loc := createTableHeadRe.FindStringSubmatchIndex(stmt); loc != nil {
			m := createTableHeadRe.FindStringSubmatch(stmt)
			schema := sqlName(m[1])
			if schema == "" {
				schema = defaultSchema
			}
			name := sqlName(m[2])
			rest := strings.TrimSpace(stmt[loc[1]:])

			// Partition child table: CREATE TABLE child PARTITION OF parent ...
			if pm := partitionOfRe.FindStringSubmatch(rest); pm != nil {
				parent := key(pm[1], pm[2])
				partitionCounts[parent]++
				continue
			}

			body, tail, ok := extractParenBody(rest)
			if !ok {
				continue
			}
			id := key(m[1], m[2])
			if _, exists := tableMap[id]; exists {
				continue
			}

			t := &TableInfo{
				Schema: schema,
				Name:   name,
				Source: source,
			}
			if pb := partitionByRe.FindStringSubmatch(tail); pb != nil {
				t.PartitionBy = strings.ToUpper(pb[1]) + " (" + strings.TrimSpace(pb[2]) + ")"
			}

			for _, item := range splitTopLevelComma(body) {
				line := strings.TrimSpace(item)
				if line == "" {
					continue
				}
				upper := strings.ToUpper(line)
				if strings.HasPrefix(upper, "PRIMARY KEY") || strings.HasPrefix(upper, "CONSTRAINT") ||
					strings.HasPrefix(upper, "UNIQUE") || strings.HasPrefix(upper, "CHECK") ||
					strings.HasPrefix(upper, "FOREIGN KEY") || strings.HasPrefix(upper, "EXCLUDE") ||
					strings.HasPrefix(upper, "LIKE ") {
					if fk := fkInlineRe.FindStringSubmatch(line); len(fk) >= 2 {
						t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Column: "fk", RefTable: fk[1], RefColumn: fk[2]})
					}
					continue
				}
				fields := strings.Fields(line)
				if len(fields) < 2 {
					continue
				}
				colName := sqlName(fields[0])
				if !isSQLIdent(colName) {
					continue
				}
				colType := extractColumnType(fields[1:])
				if colType == "" {
					continue
				}
				notNull := strings.Contains(upper, "NOT NULL")
				isPK := strings.Contains(upper, "PRIMARY KEY")
				if colName == "tenant_id" {
					t.HasTenantID = true
				}
				t.Columns = append(t.Columns, ColumnInfo{
					Name:    colName,
					Type:    colType,
					NotNull: notNull,
					IsPK:    isPK,
				})
				if fk := fkInlineRe.FindStringSubmatch(line); len(fk) >= 2 {
					t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Column: colName, RefTable: fk[1], RefColumn: fk[2]})
				}
			}

			tableMap[id] = t
			order = append(order, id)
			continue
		}

		// 2. Row security settings in migration order.
		applyRowSecurity(stmt, lookup)

		// 3. ALTER TABLE ... ADD COLUMN ...
		if m := alterAddColRe.FindStringSubmatch(stmt); m != nil {
			if t := lookup(m[1], m[2]); t != nil {
				colName := sqlName(m[3])
				if isSQLIdent(colName) {
					exists := false
					for _, c := range t.Columns {
						if c.Name == colName {
							exists = true
							break
						}
					}
					if !exists {
						restFields := strings.Fields(m[4])
						colType := extractColumnType(restFields)
						if colType != "" {
							if colName == "tenant_id" {
								t.HasTenantID = true
							}
							t.Columns = append(t.Columns, ColumnInfo{
								Name:    colName,
								Type:    colType,
								NotNull: strings.Contains(strings.ToUpper(m[4]), "NOT NULL"),
							})
						}
					}
				}
			}
		}

		// 4. ALTER TABLE ... ADD CONSTRAINT ... FOREIGN KEY
		if m := alterFKRe.FindStringSubmatch(stmt); m != nil {
			if t := lookup(m[1], m[2]); t != nil {
				t.ForeignKeys = append(t.ForeignKeys, ForeignKey{
					Column: m[3], RefTable: m[4], RefColumn: m[5],
				})
			}
		}

		// 5. CREATE INDEX ... ON table
		if m := createIndexRe.FindStringSubmatch(stmt); m != nil {
			if t := lookup(m[1], m[2]); t != nil {
				t.IndexCount++
			}
		}
	}

	for parent, cnt := range partitionCounts {
		if t, ok := tableMap[parent]; ok {
			t.PartitionCount = cnt
		}
	}

	sort.Strings(order)
	tables := make([]TableInfo, 0, len(order))
	for _, name := range order {
		tables = append(tables, *tableMap[name])
	}
	return tables
}

func extractColumnType(tokens []string) string {
	var out []string
	for _, tok := range tokens {
		u := strings.ToUpper(tok)
		if u == "NOT" || u == "NULL" || u == "DEFAULT" || u == "CONSTRAINT" ||
			u == "PRIMARY" || u == "UNIQUE" || u == "CHECK" || u == "REFERENCES" || u == "GENERATED" {
			break
		}
		out = append(out, tok)
		if len(out) >= 4 {
			break
		}
	}
	raw := strings.Join(out, " ")
	switch strings.ToLower(raw) {
	case "timestamp with time zone":
		return "timestamptz"
	case "timestamp without time zone":
		return "timestamp"
	case "time with time zone":
		return "timetz"
	case "character varying":
		return "varchar"
	default:
		return raw
	}
}

var sqlIdentRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func isSQLIdent(s string) bool {
	if !sqlIdentRe.MatchString(s) {
		return false
	}
	switch strings.ToUpper(s) {
	case "CHECK", "CONSTRAINT", "PRIMARY", "UNIQUE", "FOREIGN", "REFERENCES", "AND", "OR", "NOT", "IN", "CASE", "WHEN", "THEN", "ELSE", "END":
		return false
	}
	return true
}
