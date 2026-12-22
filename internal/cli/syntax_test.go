package cli

import (
	"strings"
	"testing"
)

func TestMigrateSyntaxFlags(t *testing.T) {
	for _, flags := range [][]string{{"-migrate-syntax=false"}, {"-migrate-syntax", "-apply="}, {"-check", "-migrate-syntax"}, {"-migrate-syntax", "-fmt"}, {"-migrate-syntax", "-inspect-migration"}, {"-migrate-syntax", "extra"}} {
		if err := runGen(append([]string{"app", "-dir", t.TempDir()}, flags...)); err == nil || !strings.Contains(err.Error(), "gen app -migrate-syntax") {
			t.Fatal(flags, err)
		}
	}
}
