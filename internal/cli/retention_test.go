package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/internal/retention"
	"github.com/forgeplex/appkit/outbox"
	"github.com/google/uuid"
)

func TestRetentionRunbook(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := t.Context()
	schema := "ops" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec := func(stmt string) {
		t.Helper()
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	exec(outbox.MigrationSQL(schema) + retention.MigrationSQL(schema))
	dir := t.TempDir()
	config := "version: 2\nkind: domain\ndomain: " + schema + "\nmodule: example.org/catalog\npostgres: true\n"
	write := func(settings string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".appkit.yml"), []byte(config+settings), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("retention: {outboxDays: 14}\n")
	t.Setenv("APPKIT_RETENTION_URL", "")
	if err := runRetention([]string{"preview", "-dir", dir}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "APPKIT_RETENTION_URL") {
		t.Fatalf("unexpected fallback %v", err)
	}
	t.Setenv("APPKIT_RETENTION_URL", os.Getenv("TEST_DATABASE_URL"))
	cmd := func(action string, flags ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := runRetention(append([]string{action, "-dir", dir}, flags...), &out); err != nil {
			t.Fatal(action, err)
		}
		t.Logf("retention %s succeeded", action)
		return out.Bytes()
	}
	preview := func(want string) retention.Preview {
		t.Helper()
		var v retention.Preview
		if err := json.Unmarshal(cmd("preview"), &v); err != nil || v.Items[0].State != want {
			t.Fatal(v, err)
		}
		return v
	}
	v := preview("paused")
	cmd("resume", "-digest", v.Digest, "-reason", "reviewed")
	preview("active")
	cmd("pause", "-reason", "hold")
	preview("paused")
	cmd("resume", "-digest", v.Digest, "-reason", "hold lifted")
	preview("active")
	// A retried event returns to delivery. A disposed event is preserved
	// separately. Repeating the command must never turn into a retry.
	redrive, dispose, pending := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec("INSERT INTO " + schema + `.outbox(id,topic,payload,failed_at) VALUES
	('` + redrive + `','redrive','{}',now()),('` + dispose + `','archived','{"x":1}',now()),('` + pending + `','unresolved','{}',NULL)`)
	if err := runOutbox([]string{"-schema", schema, redrive}); err != nil {
		t.Fatal(err)
	}
	finish := func(id string) error {
		return runOutbox([]string{"-schema", schema, "-dispose", "-reason", "ticket-1", id})
	}
	if finish(pending) == nil || finish(redrive) == nil {
		t.Fatal("moved non-dead event")
	}
	cmd("pause", "-reason", "freeze")
	if finish(dispose) == nil {
		t.Fatal("disposed while paused")
	}
	cmd("resume", "-digest", v.Digest, "-reason", "reviewed")
	exec("CREATE FUNCTION " + schema + `.bad_copy() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.checksum=''::bytea; RETURN NEW; END $$; CREATE TRIGGER bad_copy BEFORE INSERT ON ` + schema + ".retention_log FOR EACH ROW EXECUTE FUNCTION " + schema + ".bad_copy()")
	if err := finish(dispose); err == nil {
		t.Fatal("a damaged copy was accepted")
	}
	exec("DROP TRIGGER bad_copy ON " + schema + ".retention_log")
	if err := finish(dispose); err != nil {
		t.Fatal(err)
	}
	if finish(dispose) == nil {
		t.Fatal("reported duplicate move")
	}
	if n, err := outbox.NewDeadLetters(pool, schema).Retry(ctx, dispose); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	var saved struct {
		Reason, Actor string
		Content       struct{ ID, Topic string }
	}
	if err := json.Unmarshal(cmd("restore", "-kind", "dead_letter", "-id", dispose), &saved); err != nil || saved.Content.ID != dispose || saved.Content.Topic != "archived" || saved.Actor == "" || saved.Reason != "ticket-1" {
		t.Fatal(saved, err)
	}
	var remaining int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+schema+".outbox WHERE failed_at IS NULL AND published_at IS NULL").Scan(&remaining); err != nil || remaining != 2 {
		t.Fatal(remaining, err)
	}
	write("")
	cmd("pause", "-reason", "rollback")
	if err := runRetention([]string{"resume", "-dir", dir, "-digest", v.Digest, "-reason", "removed"}, &bytes.Buffer{}); err == nil {
		t.Fatal("approved a removed policy")
	}
	cmd("restore", "-kind", "dead_letter", "-id", dispose)
}
