// Package timenow 在核心业务包中禁止直接调用 time.Now()。
//
// 账务、计费、过期判定等需要确定性单测的核心业务包应注入时钟（now func() time.Time），
// 而不是散落调用全局 time.Now()。
//
// 默认仅检查 .appkit.yml 声明的业务包；-scope 可覆盖这个范围。
//
// 默认只查非生成生产代码（_test.go 与生成文件不查），-tests=true 连测试一起查。
package timenow

import (
	"go/ast"

	"golang.org/x/tools/go/analysis"

	"github.com/forgeplex/appkit/lint/internal/calltarget"
	"github.com/forgeplex/appkit/lint/internal/directive"
	"github.com/forgeplex/appkit/lint/internal/domainpath"
	"github.com/forgeplex/appkit/lint/internal/prodfiles"
	"github.com/forgeplex/appkit/lint/internal/scopeflag"
)

// Analyzer 是 timenow 检查器。
var Analyzer = &analysis.Analyzer{
	Name: "timenow",
	Doc:  "在业务包或 -timenow.scope 圈定的包中禁止直接调用 time.Now()，强制注入时钟以保证确定性单测",
	Run:  run,
}

var (
	scope = &scopeflag.RegexFlag{}
	tests bool
)

func init() {
	Analyzer.Flags.Var(scope, "scope", "正则表达式，仅检查 import path 匹配的包；默认只查 .appkit.yml 声明的业务包")
	Analyzer.Flags.BoolVar(&tests, "tests", false, "是否检查 _test.go（默认只查生产代码）")
}

func run(pass *analysis.Pass) (any, error) {
	if !scope.MatchDefault(pass.Pkg.Path(), func() bool { return domainpath.Business(pass) }) {
		return nil, nil
	}
	files := prodfiles.NonGeneratedFiles(pass.Fset, pass.Files, !tests)
	ignores := directive.Parse(pass, files, pass.Analyzer.Name)

	visit := func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if !calltarget.IsFunc(pass.TypesInfo, call.Fun, "time", "Now") {
			return true
		}
		if ignores.Ignored(pass.Fset, call.Pos()) {
			return true
		}
		pass.Reportf(call.Pos(),
			"禁止在受控业务包中直接调用 time.Now()：请通过注入时钟（now func() time.Time）保证确定性测试")
		return true
	}
	for _, f := range files {
		ast.Inspect(f, visit)
	}
	return nil, nil
}
