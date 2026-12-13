package viz

import (
	"regexp"
	"strings"
)

// Only direct statements and a closed, unconditional FOREACH over literal
// table names are evidence. Never evaluate migration SQL during a viz scan.
var (
	rowSecurityDDL = regexp.MustCompile(`(?i)^ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?` + sqlSchemaPrefix + `(` + simpleSQLName + `|%I)\s+(ENABLE|DISABLE|FORCE|NO\s+FORCE)\s+ROW\s+LEVEL\s+SECURITY$`)
	tableLoop      = regexp.MustCompile(`(?is)^DO\s+\$\w*\$\s*DECLARE\s+(\w+)\s+text\s*;\s*BEGIN\s+FOREACH\s+(\w+)\s+IN\s+ARRAY\s+ARRAY\s*\[([^\]]+)\]\s+LOOP\s+(.+?)\s+END\s+LOOP\s*;\s*END\s*;?\s*\$\w*\$$`)
	tableLiteral   = regexp.MustCompile(`^'([a-zA-Z_]\w*)'$`)
	loopFormat     = regexp.MustCompile(`(?is)^EXECUTE\s+format\s*\(\s*'([^';]+)'\s*,\s*([\w\s,]+)\s*\)$`)
	loopCompanion  = regexp.MustCompile(`(?i)^(?:DROP|CREATE)\s+(?:TRIGGER|POLICY)\s+`)
)

func applyRowSecurity(stmt string, lookup func(schema, name string) *TableInfo) {
	apply := func(m []string, name string) {
		t := lookup(m[1], name)
		if t == nil {
			return
		}
		switch strings.ToUpper(m[3]) {
		case "ENABLE":
			t.EnableRLS = true
		case "DISABLE":
			t.EnableRLS = false
		case "FORCE":
			t.ForceRLS = true
		default:
			t.ForceRLS = false // NO FORCE
		}
	}
	if ddl := rowSecurityDDL.FindStringSubmatch(stmt); ddl != nil {
		if ddl[2] != "%I" {
			apply(ddl, ddl[2])
		}
		return
	}
	m := tableLoop.FindStringSubmatch(stmt)
	if m == nil || !strings.EqualFold(m[1], m[2]) {
		return
	}
	var names []string
	for token := range strings.SplitSeq(m[3], ",") {
		match := tableLiteral.FindStringSubmatch(strings.TrimSpace(token))
		if match == nil {
			return
		}
		names = append(names, match[1])
	}
	// Validate the entire body before applying any changes. Branches,
	// assignments, dynamic arguments and early exits make it ambiguous.
	var changes [][]string
	for step := range strings.SplitSeq(m[4], ";") {
		step = strings.TrimSpace(step)
		if step == "" {
			continue
		}
		f := loopFormat.FindStringSubmatch(step)
		if f == nil {
			return
		}
		for arg := range strings.SplitSeq(f[2], ",") {
			if !strings.EqualFold(strings.TrimSpace(arg), m[1]) {
				return
			}
		}
		if loopCompanion.MatchString(f[1]) {
			continue
		}
		ddl := rowSecurityDDL.FindStringSubmatch(f[1])
		if ddl == nil || ddl[2] != "%I" || strings.Contains(f[2], ",") {
			return
		}
		changes = append(changes, ddl)
	}
	for _, change := range changes {
		for _, name := range names {
			apply(change, `"`+name+`"`)
		}
	}
}
