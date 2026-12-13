package acceptance

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDecisionRegister(t *testing.T) {
	doc := string(read(t, "../../docs/adr/0248-baseline.md"))
	next := 1
	for _, line := range strings.Split(doc, "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		fields := strings.Split(line, "|")
		if _, err := strconv.Atoi(strings.TrimSpace(fields[1])); err != nil {
			continue
		}
		if len(fields) != 8 || strings.TrimSpace(fields[1]) != strconv.Itoa(next) {
			t.Fatalf("expected decision %d, got %s", next, line)
		}
		for _, field := range fields[2:7] {
			if strings.TrimSpace(field) == "" {
				t.Errorf("decision %d has an empty field", next)
			}
		}
		if !strings.Contains(fields[4], "https://github.com/forgeplex/appkit/issues/") {
			t.Errorf("decision %d missing issue", next)
		}
		path := strings.Trim(strings.TrimSpace(fields[5]), "`")
		if _, err := os.Stat(filepath.Join("../..", path)); err != nil {
			t.Errorf("decision %d: %v", next, err)
		}
		next++
	}
	if next != 93 {
		t.Fatalf("got %d decisions, want 92", next-1)
	}
}
