package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/doctor"
)

func TestDoctorModulesCommand(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOMODCACHE", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module private.invalid/kit\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-modules", "-dir", dir, "-module", "private.invalid/kit"}
	var buf bytes.Buffer
	if err := doctorCommand(args, &buf); err != nil || !strings.Contains(buf.String(), "root standalone appkit [ok]") || strings.Contains(buf.String(), "private.invalid") {
		t.Fatalf("text: %v %s", err, &buf)
	}
	buf.Reset()
	if err := doctorCommand(append(args, "-json"), &buf); err != nil {
		t.Fatal(err)
	}
	var report doctor.ModulesReport
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil || len(report.Modules) != 1 || report.Modules[0].Source != "main" || strings.Contains(buf.String(), "private.invalid") {
		t.Fatalf("json: %v %s", err, &buf)
	}
	for _, invalid := range [][]string{{"-json"}, {"-modules", "extra"}, {"-modules", "-module", "https://private.invalid"}} {
		if err := doctorCommand(invalid, &buf); err == nil || strings.Contains(err.Error(), "private.invalid") {
			t.Fatalf("unsafe or missing error for %q: %v", invalid, err)
		}
	}
}
