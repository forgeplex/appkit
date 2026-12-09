package archcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckRouteDocs(t *testing.T) {
	dir := t.TempDir()
	modDir := filepath.Join(dir, "internal", "module")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := `package module

import "net/http"

func register(reg any) {
	// Exempt ping route
	reg.MountPublic("GET /demo/v1/ping", NewProbeHandler())

	// Properly documented route
	// @route Create an item
	// @route res: 201 ItemResponse
	reg.MountPermission("POST /demo/v1/items", "demo:write", handleCreate)

	// Missing @route -> advice only
	reg.MountPermission("GET /demo/v1/items", "demo:read", handleList)

	// Unknown directive -> blocking violation
	// @route Create broken
	// @route bogus: nope
	reg.MountPermission("POST /demo/v1/broken", "demo:write", handleBroken)

	// Empty summary -> blocking violation
	// @route
	reg.MountPermission("DELETE /demo/v1/empty", "demo:write", handleEmpty)
}
`
	if err := os.WriteFile(filepath.Join(modDir, "module.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	var advice []Violation
	vs, err := checkRouteDocs(dir, &advice)
	if err != nil {
		t.Fatalf("checkRouteDocs: %v", err)
	}
	if len(vs) != 2 {
		t.Fatalf("expected 2 blocking violations (unknown directive + empty summary), got %d: %+v", len(vs), vs)
	}
	if len(advice) != 1 || !strings.Contains(advice[0].Msg, "GET /demo/v1/items") {
		t.Fatalf("expected 1 advice for GET /demo/v1/items, got %+v", advice)
	}
}
