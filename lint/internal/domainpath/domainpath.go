// Package domainpath supplies default scopes for domain-only analyzers.
package domainpath

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/tools/go/analysis"
)

var domainName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// Business matches only internal/<domain> and its subpackages in the enclosing
// module. With no domain manifest (or no module metadata), callers can still opt
// in with -scope. appkit check owns manifest validation and diagnostics.
func Business(pass *analysis.Pass) bool { return matches(pass, true) }

// Postgres matches only internal/postgres and its subpackages in a domain module.
func Postgres(pass *analysis.Pass) bool { return matches(pass, false) }

func matches(pass *analysis.Pass, business bool) bool {
	m := pass.Module
	if m == nil || m.Dir == "" {
		return false
	}
	// The manifest is module metadata, not one of the source files in pass.ReadFile.
	data, err := os.ReadFile(filepath.Join(m.Dir, ".appkit.yml"))
	if err != nil {
		return false
	}
	var cfg struct {
		Kind    string `yaml:"kind"`
		Version int    `yaml:"version"`
		Domain  string `yaml:"domain"`
	}
	if yaml.Unmarshal(data, &cfg) != nil || cfg.Version != 1 || (cfg.Kind != "" && cfg.Kind != "domain") || !domainName.MatchString(cfg.Domain) {
		return false
	}
	component := "postgres"
	if business {
		component = cfg.Domain
	}
	prefix := m.Path + "/internal/" + component
	pkg := pass.Pkg.Path()
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}
