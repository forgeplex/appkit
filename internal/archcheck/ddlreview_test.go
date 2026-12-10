package archcheck_test

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
)

func TestDetachedDDLReview(t *testing.T) {
	const migration = "db/migrations/0007_partition.sql"
	const review = "db/migration-reviews/0007_partition.json"
	const sql = "ALTER TABLE webhook.deliveries RENAME TO deliveries_legacy;\nDROP TABLE webhook.deliveries_legacy;\nDROP TABLE webhook.unreviewed;\n"
	makeReview := func(src string, drops string) string {
		return fmt.Sprintf(`{"sha256":"%x","drop_tables":%s}`, sha256.Sum256([]byte(src)), drops)
	}
	const drop = `[{"line":2,"reason":"Replacement data was verified before removing the legacy table."}]`
	for _, tc := range []struct {
		name, migrationSQL, record string
		want                       []string
	}{
		{"no review", sql, "", []string{"DROP TABLE", "DROP TABLE"}},
		{"exact bytes and line", sql, makeReview(sql, drop), []string{"DROP TABLE"}},
		{"byte change revokes approval", "-- changed\n" + sql, makeReview(sql, drop), []string{"SHA-256", "DROP TABLE", "DROP TABLE"}},
		{"empty reason", sql, makeReview(sql, `[{"line":2,"reason":"  "}]`), []string{"reason", "DROP TABLE", "DROP TABLE"}},
		{"duplicate line", sql, makeReview(sql, `[{"line":2,"reason":"a"},{"line":2,"reason":"b"}]`), []string{"重复", "DROP TABLE", "DROP TABLE"}},
		{"wrong line", sql, makeReview(sql, `[{"line":1,"reason":"checked"}]`), []string{"单表 DROP TABLE", "DROP TABLE", "DROP TABLE"}},
		{"malformed review", sql, makeReview(sql, drop) + ` {}`, []string{"JSON", "DROP TABLE", "DROP TABLE"}},
		{"unrelated new migration is checked", sql, makeReview(sql, drop), []string{"DROP TABLE", "DROP TABLE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{migration: tc.migrationSQL}
			if tc.record != "" {
				files[review] = tc.record
			}
			if tc.name == "unrelated new migration is checked" {
				files["db/migrations/0008_new.sql"] = "DROP TABLE webhook.another;\n"
			}
			vs, err := archcheck.CheckMigrationDDL(writeRepo(t, files))
			if err != nil {
				t.Fatal(err)
			}
			if len(vs) != len(tc.want) {
				t.Fatalf("got %v, want %v", vs, tc.want)
			}
			for i, w := range tc.want {
				if !strings.Contains(vs[i].Msg, w) {
					t.Errorf("violation %d: %v, want %q", i, vs[i], w)
				}
			}
			if tc.name == "exact bytes and line" && vs[0].Line != 3 {
				t.Fatalf("review must not affect the next drop: %v", vs)
			}
		})
	}
}

func TestDetachedDDLReviewRejectsBroaderDDL(t *testing.T) {
	for _, sql := range []string{
		"DROP TABLE webhook.old CASCADE;\n",
		"DROP TABLE webhook.old, webhook.other;\n",
		"DROP TABLE old;\n",
		"DROP TABLE webhook.old; DROP TABLE webhook.other;\n",
		"TRUNCATE webhook.old;\n",
		"CREATE INDEX CONCURRENTLY idx ON webhook.old (id);\n",
	} {
		t.Run(sql, func(t *testing.T) {
			vs, err := archcheck.CheckMigrationDDL(writeRepo(t, map[string]string{
				"db/migrations/0007_partition.sql":         sql,
				"db/migration-reviews/0007_partition.json": fmt.Sprintf(`{"sha256":"%x","drop_tables":[{"line":1,"reason":"reviewed"}]}`, sha256.Sum256([]byte(sql))),
			}))
			if err != nil || len(vs) < 2 || !strings.Contains(vs[0].Msg, "单表 DROP TABLE") {
				t.Fatalf("need both a review error and the original DDL error, got %v, %v", vs, err)
			}
		})
	}
}

func TestDetachedDDLReviewCannotBeOrphaned(t *testing.T) {
	vs, err := archcheck.CheckMigrationDDL(writeRepo(t, map[string]string{"db/migration-reviews/0007_removed.json": `{}`}))
	if err != nil || len(vs) != 1 || !strings.Contains(vs[0].Msg, "没有对应迁移") {
		t.Fatalf("orphaned review should block: %v, %v", vs, err)
	}
}
