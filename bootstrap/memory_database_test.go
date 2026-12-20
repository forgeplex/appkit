package bootstrap

import (
	"os"
	"strings"
	"testing"
)

func TestCoreInMemoryDatabase(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("config", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("config/dev.yaml", []byte("invalid: ["), 0600); err != nil {
		t.Fatal(err)
	}
	opts := ProfileOptions{Service: "memorytest", Capabilities: Capabilities{PostgreSQL: true}}
	t.Setenv("MEMORYTEST_DATABASE__URL", "secret-override")
	if _, err := NewCoreWithDatabase(t.Context(), opts, Database{}); err == nil || !strings.Contains(err.Error(), "conflict") || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	opts.DisableEnvOverride = true
	if _, err := NewCoreWithDatabase(t.Context(), opts, Database{}); err == nil || !strings.Contains(err.Error(), "database.url") {
		t.Fatal(err)
	}
	if _, err := NewCoreWithDatabase(t.Context(), opts, Database{URL: "secret-url", QueryExecMode: "secret-mode"}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	fileOpts := opts
	fileOpts.ConfigFile = "config/dev.yaml"
	if _, err := NewCoreWithDatabase(t.Context(), fileOpts, Database{}); err == nil || !strings.Contains(err.Error(), "ConfigFile") {
		t.Fatal(err)
	}
	if url := os.Getenv("TEST_DATABASE_URL"); url != "" {
		db := Database{URL: url, MaxConns: 3}
		core, err := NewCoreWithDatabase(t.Context(), opts, db)
		if err != nil {
			t.Fatal(err)
		}
		defer core.Close(t.Context())
		if core.deps.Base.Database != db || len(core.deps.Config.Files) != 0 || core.pool.Config().MaxConns != 3 {
			t.Fatal("database binding mismatch")
		}
	}
}
