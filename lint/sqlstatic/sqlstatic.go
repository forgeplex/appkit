// Package sqlstatic flags inline dynamic string construction at known pgx SQL
// arguments. It is not a data-flow or SQL parser and does not attest safety.
package sqlstatic

import (
	"go/ast"
	"go/token"

	"golang.org/x/tools/go/analysis"

	"github.com/forgeplex/appkit/lint/internal/calltarget"
	"github.com/forgeplex/appkit/lint/internal/directive"
	"github.com/forgeplex/appkit/lint/internal/domainpath"
	"github.com/forgeplex/appkit/lint/internal/prodfiles"
	"github.com/forgeplex/appkit/lint/internal/scopeflag"
)

const pgx = "github.com/jackc/pgx/v5"

var Analyzer = &analysis.Analyzer{
	Name: "sqlstatic",
	Doc:  "禁止在 pgx 查询参数内直接拼接动态 SQL；值用参数占位符，动态标识符用 pgx.Identifier.Sanitize",
	Run:  run,
}

var scope scopeflag.RegexFlag
var tests bool

func init() {
	Analyzer.Flags.Var(&scope, "scope", "匹配包 import path 的正则；默认只查域的 internal/postgres")
	Analyzer.Flags.BoolVar(&tests, "tests", false, "同时检查 _test.go")
}

func run(pass *analysis.Pass) (any, error) {
	if !scope.MatchDefault(pass.Pkg.Path(), func() bool { return domainpath.Postgres(pass) }) {
		return nil, nil
	}
	files := prodfiles.NonGeneratedFiles(pass.Fset, pass.Files, !tests)
	ignores := directive.Parse(pass, files, pass.Analyzer.Name)
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			idx, ok := sqlArg(pass, c.Fun)
			if ok && idx < len(c.Args) && unsafeInline(pass, c.Args[idx]) && !ignores.Ignored(pass.Fset, c.Pos()) && !ignores.Ignored(pass.Fset, c.Args[idx].Pos()) {
				pass.Reportf(c.Args[idx].Pos(), "不要内联拼接动态 SQL：值用 $1 等参数，标识符用 pgx.Identifier.Sanitize()；已验证的其他写法须用带理由的 appkit:ignore sqlstatic")
			}
			return true
		})
	}
	return nil, nil
}

func sqlArg(pass *analysis.Pass, expr ast.Expr) (int, bool) {
	fn := calltarget.Func(pass.TypesInfo, expr)
	recv := calltarget.Receiver(fn)
	if recv == nil || recv.Pkg() == nil {
		return 0, false
	}
	base := calltarget.ArgBase(pass.TypesInfo, expr)
	pkg, name := recv.Pkg().Path(), recv.Name()
	if pkg == pgx && name == "Batch" && fn.Name() == "Queue" {
		return base, true
	}
	switch fn.Name() {
	case "Exec", "Query", "QueryRow":
	default:
		return 0, false
	}
	switch pkg {
	case pgx:
		return base + 1, name == "Conn" || name == "Tx"
	case pgx + "/pgxpool":
		return base + 1, name == "Pool" || name == "Conn"
	case "github.com/forgeplex/appkit/pgtx":
		return base + 1, name == "DB"
	}
	return 0, false
}

func unsafeInline(pass *analysis.Pass, expr ast.Expr) bool {
	switch e := ast.Unparen(expr).(type) {
	case *ast.BinaryExpr:
		return e.Op == token.ADD && !constantOrIdentifier(pass, e)
	case *ast.CallExpr:
		return calltarget.IsFunc(pass.TypesInfo, e.Fun, "fmt", "Sprintf")
	}
	return false
}

func constantOrIdentifier(pass *analysis.Pass, expr ast.Expr) bool {
	if pass.TypesInfo.Types[expr].Value != nil {
		return true
	}
	switch e := ast.Unparen(expr).(type) {
	case *ast.BinaryExpr:
		return e.Op == token.ADD && constantOrIdentifier(pass, e.X) && constantOrIdentifier(pass, e.Y)
	case *ast.CallExpr:
		fn := calltarget.Func(pass.TypesInfo, e.Fun)
		recv := calltarget.Receiver(fn)
		return recv != nil && recv.Pkg() != nil && recv.Pkg().Path() == pgx && recv.Name() == "Identifier" && fn.Name() == "Sanitize"
	}
	return false
}
