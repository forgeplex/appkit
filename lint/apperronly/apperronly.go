// Package apperronly catches direct construction of plain errors in domain code.
package apperronly

import (
	"go/ast"

	"golang.org/x/tools/go/analysis"

	"github.com/forgeplex/appkit/lint/internal/calltarget"
	"github.com/forgeplex/appkit/lint/internal/directive"
	"github.com/forgeplex/appkit/lint/internal/domainpath"
	"github.com/forgeplex/appkit/lint/internal/prodfiles"
	"github.com/forgeplex/appkit/lint/internal/scopeflag"
)

var Analyzer = &analysis.Analyzer{
	Name: "apperronly",
	Doc:  "业务包不要直接调用 errors.New 或 fmt.Errorf；使用 apperr 错误码并用 WithCause 保留原因",
	Run:  run,
}

var scope scopeflag.RegexFlag
var tests bool

func init() {
	Analyzer.Flags.Var(&scope, "scope", "匹配包 import path 的正则；默认只查 .appkit.yml 声明的业务包")
	Analyzer.Flags.BoolVar(&tests, "tests", false, "同时检查 _test.go")
}

func run(pass *analysis.Pass) (any, error) {
	if !scope.MatchDefault(pass.Pkg.Path(), func() bool { return domainpath.Business(pass) }) {
		return nil, nil
	}
	files := prodfiles.NonGeneratedFiles(pass.Fset, pass.Files, !tests)
	ignores := directive.Parse(pass, files, pass.Analyzer.Name)
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if ok && (calltarget.IsFunc(pass.TypesInfo, c.Fun, "errors", "New") || calltarget.IsFunc(pass.TypesInfo, c.Fun, "fmt", "Errorf")) && !ignores.Ignored(pass.Fset, c.Pos()) {
				pass.Reportf(c.Pos(), "业务包禁止直接调用 errors.New / fmt.Errorf：使用有稳定错误码的 apperr，原始错误用 WithCause 保留")
			}
			return true
		})
	}
	return nil, nil
}
