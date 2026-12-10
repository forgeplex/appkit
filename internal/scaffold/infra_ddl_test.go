package scaffold

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/idem"
	"github.com/forgeplex/appkit/outbox"
)

// Only CREATE TABLE definitions are disallowed. Mentions, queries, ALTERs and
// unrelated tutorial tables remain valid.
var createTable = regexp.MustCompile(`(?i)\bCREATE\s+(?:(?:UNLOGGED|TEMP(?:ORARY)?)\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:(?:"[^"]+"|[a-z_][a-z0-9_]*|\{\{[^}]+\}\}|<[^>]+>)\s*\.\s*)?"?([a-z_][a-z0-9_]*)"?\s*\(`)

func TestInfraDDLNotCopiedIntoTemplatesOrDocs(t *testing.T) {
	tables := map[string]bool{}
	for _, ddl := range []string{outbox.MigrationSQL("lintprobe"), idem.MigrationSQL("lintprobe"), audit.MigrationSQL("lintprobe"), audit.ArchiveMigrationSQL("lintprobe")} {
		matches := createTable.FindAllStringSubmatch(ddl, -1)
		if len(matches) == 0 {
			t.Fatal("框架 MigrationSQL 未收集到表名，检查守卫失效")
		}
		for _, match := range matches {
			tables[strings.ToLower(match[1])] = true
		}
	}
	for _, root := range []string{"templates", "../../docs"} {
		if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if root != "templates" && filepath.Ext(path) != ".md" {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range createTable.FindAllSubmatchIndex(data, -1) {
				if tbl := strings.ToLower(string(data[m[2]:m[3]])); tables[tbl] {
					t.Errorf("%s:%d: %s 是框架表；请引用对应的 MigrationSQL，不要维护 DDL 副本", path, 1+strings.Count(string(data[:m[0]]), "\n"), tbl)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
