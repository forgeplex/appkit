package domainpath

import "testing"

// 测试替身包必须排除：它们只被 _test.go 引用，是假件而不是线上代码。
// prodfiles 只能剔 _test.go 文件，剔不掉"非 _test 文件形式的测试替身"，
// 所以按包名补这一道。domain-files 的 internal/files/filestest 就是实例。
func TestInScopeExcludesTestHelperPackages(t *testing.T) {
	prefix := "example.test/mod/internal/files"
	for _, pkg := range []string{
		"example.test/mod/internal/files/filestest",
		"example.test/mod/internal/files/testutil",
		"example.test/mod/internal/files/mock",
		"example.test/mod/internal/files/fakes",
	} {
		if inScope(pkg, prefix, true) {
			t.Errorf("%s 是测试替身包，不应算业务包", pkg)
		}
	}
}

func TestInScopeKeepsRealBusinessPackages(t *testing.T) {
	prefix := "example.test/mod/internal/files"
	for _, pkg := range []string{
		"example.test/mod/internal/files",
		"example.test/mod/internal/files/service",
		"example.test/mod/internal/files/upload",
	} {
		if !inScope(pkg, prefix, true) {
			t.Errorf("%s 是业务包，应被检查", pkg)
		}
	}
}

// 外部的包不该因为名字像就受影响。
func TestInScopeRejectsOutsidePrefix(t *testing.T) {
	prefix := "example.test/mod/internal/files"
	for _, pkg := range []string{
		"example.test/mod/internal/http",
		"example.test/other/internal/files",
	} {
		if inScope(pkg, prefix, true) {
			t.Errorf("%s 不在 %s 之内", pkg, prefix)
		}
	}
}

// business=false 时（postgres 组件）不看测试替身规则。
func TestInScopePostgresKeepsAllSubpackages(t *testing.T) {
	prefix := "example.test/mod/internal/postgres"
	if !inScope("example.test/mod/internal/postgres/mock", prefix, false) {
		t.Error("非 business 判定不应套用测试替身排除")
	}
}
