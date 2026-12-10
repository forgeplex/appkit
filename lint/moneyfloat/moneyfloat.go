// Package moneyfloat 检查 float32/float64 在业务代码中的出现。
//
// 报告位置：struct 字段类型、变量/常量声明类型、函数参数与返回值、显式类型转换。
// 金额与业务数值必须用 money.Money 或 decimal 表示（见 appkit docs/DESIGN.md §7）。
//
// 本检查器故意不区分"金额"与"合法的数学计算"——time 换算等场景里的 float
// 同样会被报告。用 -scope 正则把检查圈定在业务包（如 internal/ledger），
// 而不是给检查器加豁免启发式。
//
// 默认只查生产代码（_test.go 不查），-tests=true 连测试一起查。
package moneyfloat

import (
	"flag"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"regexp"

	"golang.org/x/tools/go/analysis"

	"github.com/forgeplex/appkit/lint/internal/directive"
	"github.com/forgeplex/appkit/lint/internal/prodfiles"
)

// Analyzer 是 moneyfloat 检查器。
var Analyzer = &analysis.Analyzer{
	Name: "moneyfloat",
	Doc:  "禁止 float32/float64 出现在 struct 字段、变量/常量声明、函数参数与返回值、显式类型转换中；金额与业务数值改用 money.Money 或 decimal",
	Run:  run,
}

// scope 是 -scope flag：正则匹配包 import path 才检查；空 = 检查全部包。
var scope = &regexFlag{}

// skip 是 -skip flag：匹配的包整体排除在外。
//
// 为什么需要它：`scope` 只能正向圈定包，而 Go 的 regexp（RE2）不支持负向
// 断言，无法表达"除指标包以外"。指标、遥测、基准这类包天然处理 float——
// 延迟、速率、分位数——它们不是金额，却会让 moneyfloat 报出大量噪声，
// 团队随后就会关掉整条规则。用一个独立的正则排除它们，比给每个字段写
// 豁免诚实，也更容易在全组织统一维护。
var skip = &regexFlag{}

// tests 是 -tests flag：是否连 _test.go 一起检查（默认只查生产代码）。
var tests bool

func init() {
	Analyzer.Flags.Var(scope, "scope", "正则表达式，仅检查 import path 匹配的包；为空则检查全部包")
	Analyzer.Flags.Var(skip, "skip", "正则表达式，匹配的包整体排除（例如指标、遥测与基准包）；为空则不排除")
	Analyzer.Flags.BoolVar(&tests, "tests", false, "是否检查 _test.go（默认只查生产代码）")
}

// regexFlag 在 flag 解析期即校验正则，非法值直接报错而不是运行期崩溃。
type regexFlag struct {
	re *regexp.Regexp
}

var _ flag.Value = (*regexFlag)(nil)

func (f *regexFlag) String() string {
	if f == nil || f.re == nil {
		return ""
	}
	return f.re.String()
}

func (f *regexFlag) Set(s string) error {
	if s == "" {
		f.re = nil
		return nil
	}
	re, err := regexp.Compile(s)
	if err != nil {
		return fmt.Errorf("-scope 正则无效: %w", err)
	}
	f.re = re
	return nil
}

// floatObjs 是 universe 作用域里的 float32/float64 类型对象。
// 按对象而非按名字比较，用户自定义的同名类型不会误报。
var floatObjs = map[types.Object]bool{
	types.Universe.Lookup("float32"): true,
	types.Universe.Lookup("float64"): true,
}

func run(pass *analysis.Pass) (any, error) {
	// skip 优先于 scope：排除是更明确的意图。
	if skip.re != nil && skip.re.MatchString(pass.Pkg.Path()) {
		return nil, nil
	}
	if scope.re != nil && !scope.re.MatchString(pass.Pkg.Path()) {
		return nil, nil
	}

	files := prodfiles.Files(pass.Fset, pass.Files, !tests)
	ignores := directive.Parse(pass, files, pass.Analyzer.Name)

	// 同一 ident 可能被多个语法上下文覆盖（如 struct 字段是函数类型），按位置去重。
	reported := map[token.Pos]bool{}
	report := func(label string, expr ast.Expr) {
		for _, id := range floatIdents(pass, expr) {
			if reported[id.Pos()] || ignores.Ignored(pass.Fset, id.Pos()) {
				continue
			}
			reported[id.Pos()] = true
			pass.Reportf(id.Pos(), "%s使用 %s：金额与业务数值禁用浮点，改用 money.Money 或 decimal.Decimal", label, id.Name)
		}
	}

	filter := func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.StructType:
			for _, f := range n.Fields.List {
				report("struct 字段", f.Type)
			}
		case *ast.ValueSpec:
			if n.Type != nil {
				report("变量/常量声明", n.Type)
			}
		case *ast.FuncType:
			if n.Params != nil {
				for _, f := range n.Params.List {
					report("函数参数或返回值", f.Type)
				}
			}
			if n.Results != nil {
				for _, f := range n.Results.List {
					report("函数参数或返回值", f.Type)
				}
			}
		case *ast.CallExpr:
			// 显式类型转换：Fun 位置是类型而非函数。
			if tv, ok := pass.TypesInfo.Types[n.Fun]; ok && tv.IsType() {
				report("类型转换", n.Fun)
			}
		}
		return true
	}
	for _, f := range files {
		ast.Inspect(f, filter)
	}
	return nil, nil
}

// floatIdents 收集类型表达式里解析为内建 float32/float64 的标识符，
// 覆盖 []float64、map[string]float64、*float64、func(float64) 等复合形态。
func floatIdents(pass *analysis.Pass, expr ast.Expr) []*ast.Ident {
	var out []*ast.Ident
	ast.Inspect(expr, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if floatObjs[pass.TypesInfo.Uses[id]] {
			out = append(out, id)
		}
		return true
	})
	return out
}
