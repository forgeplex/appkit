// appkit-lint 是 forgeplex 自研 go/analysis 检查器集合。
//
// 经 go vet -vettool 或 golangci-lint module plugin 接入，用法见 lint/README.md。
package main

import (
	"flag"
	"fmt"
	"os"
	"sync"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/multichecker"

	"github.com/forgeplex/appkit/lint/apperronly"
	"github.com/forgeplex/appkit/lint/sqlstatic"

	"github.com/forgeplex/appkit/lint/authheader"
	"github.com/forgeplex/appkit/lint/callctxwrite"
	"github.com/forgeplex/appkit/lint/canonicalmoney"
	"github.com/forgeplex/appkit/lint/ctxstruct"
	"github.com/forgeplex/appkit/lint/decjson"
	"github.com/forgeplex/appkit/lint/errcmp"
	"github.com/forgeplex/appkit/lint/internal/baseline"
	"github.com/forgeplex/appkit/lint/jsonany"
	"github.com/forgeplex/appkit/lint/moneyfloat"
	"github.com/forgeplex/appkit/lint/nogoroutine"
	"github.com/forgeplex/appkit/lint/pgtxbypass"
	"github.com/forgeplex/appkit/lint/timenow"
	"github.com/forgeplex/appkit/lint/txparam"
)

var analyzers = []*analysis.Analyzer{
	apperronly.Analyzer,
	sqlstatic.Analyzer,
	moneyfloat.Analyzer,
	ctxstruct.Analyzer,
	decjson.Analyzer,
	nogoroutine.Analyzer,
	authheader.Analyzer,
	errcmp.Analyzer,
	pgtxbypass.Analyzer,
	jsonany.Analyzer,
	timenow.Analyzer,
	canonicalmoney.Analyzer,
	txparam.Analyzer,
	callctxwrite.Analyzer,
}

// withBaseline 包一层 Run，把登记在基线上的存量诊断吞掉，新债照旧报出。
// Pass.Report 是可变字段，替换它即可在不改动任何检查器的前提下统一过滤。
func withBaseline(a *analysis.Analyzer) *analysis.Analyzer {
	wrapped := *a
	origRun := a.Run
	wrapped.Run = func(pass *analysis.Pass) (any, error) {
		bl := loadBaseline()
		orig := pass.Report
		pass.Report = func(d analysis.Diagnostic) {
			if bl != nil && bl.Suppressed(a.Name, pass.Fset.Position(d.Pos), d.Message) {
				return
			}
			orig(d)
		}
		defer func() { pass.Report = orig }()
		return origRun(pass)
	}
	return &wrapped
}

// loadBaseline 在第一次真正跑检查时读基线。放在这里而不是 main 开头，
// 是因为 multichecker 会自行解析命令行；提前 Parse 会与它重复解析。
var loadBaseline = sync.OnceValue(func() *baseline.Baseline {
	bl, err := baseline.Load(*baselinePath, *baselineRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "appkit-lint: %v\n", err)
		os.Exit(2)
	}
	return bl
})

var (
	baselinePath = flag.String("baseline", "",
		"冻结已有存量的基线文件（形如 .appkit-lint-baseline.json）；只放行其中登记过的诊断，新债仍报错")
	baselineRoot = flag.String("baseline-root", ".",
		"基线里的文件路径相对此目录；默认当前目录")
)

func main() {
	// 无条件套用过滤。这里**不能**先判断 *baselinePath：multichecker 内部
	// 才解析命令行，在 main 开头读到的一律是默认值（空），判断将永远为假，
	// 基线也就从不生效。真正是否过滤由 loadBaseline 在首次运行时决定：
	// 未指定 -baseline 时是空基线，Suppressed 立即返回 false。
	active := make([]*analysis.Analyzer, 0, len(analyzers))
	for _, a := range analyzers {
		active = append(active, withBaseline(a))
	}
	multichecker.Main(active...)
}
