package localstore

import (
	"testing"
	"testing/fstest"
)

func TestMigrationPlan(t *testing.T) {
	fs := fstest.MapFS{"sqlite/000001_init.sql": {Data: []byte("SELECT 1")}, "duckdb/000001_init.sql": {Data: []byte("SELECT 2")}}
	a, e := plan(fs, SQLite)
	if e != nil {
		t.Fatal(e)
	}
	b, e := plan(fs, DuckDB)
	if e != nil || a[0].sum == b[0].sum {
		t.Fatal(e)
	}
	if _, e := plan(fs, "other"); e == nil {
		t.Fatal("unknown engine")
	}
	fs["sqlite/000003_gap.sql"] = &fstest.MapFile{Data: []byte("SELECT 3")}
	if _, e := plan(fs, SQLite); e == nil {
		t.Fatal("version gap")
	}
}
