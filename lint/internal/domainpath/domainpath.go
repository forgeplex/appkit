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

// testHelperPkg 匹配测试替身包：约定名为 <domain>test（如 filestest、stubtest），
// 或路径末段以 test 结尾。这类包只被 _test.go 引用，是假件而非线上代码：
// 让它们受"生产代码禁读墙钟/禁浮点"约束没有意义，只会逼作者写假接缝。
// prodfiles 只能剔除 _test.go 文件，剔不掉"非 _test 文件形式的测试替身"，
// 所以这里按包名补一道。
var testHelperPkg = regexp.MustCompile(`(?:^|/)(?:[a-z][a-z0-9]*test|testutil|testkit|fake|fakes|mock|mocks)$`)

// Business matches only internal/<domain> and its subpackages in the enclosing
// module. With no domain manifest (or no module metadata), callers can still opt
// in with -scope. appkit check owns manifest validation and diagnostics.
func Business(pass *analysis.Pass) bool { return matches(pass, true) }

// inScope 判定 pkg 是否落在 prefix 之内。business 为真时额外排除测试替身包，
// 理由见 testHelperPkg 的注释。
func inScope(pkg, prefix string, business bool) bool {
	if business && testHelperPkg.MatchString(pkg) {
		return false
	}
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}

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
	if yaml.Unmarshal(data, &cfg) != nil || !((cfg.Version == 1 && (cfg.Kind == "" || cfg.Kind == "domain")) || (cfg.Version == 2 && cfg.Kind == "domain")) || !domainName.MatchString(cfg.Domain) {
		return false
	}
	component := "postgres"
	if business {
		component = cfg.Domain
	}
	prefix := m.Path + "/internal/" + component
	return inScope(pass.Pkg.Path(), prefix, business)
}
