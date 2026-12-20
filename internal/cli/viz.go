// appkit viz —— 工作区架构可视化工作台与统一治理 Lint 子命令（实现见 internal/viz）。
package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/viz"
)

func init() {
	register(Command{
		Name:    "viz",
		Summary: "工作区架构可视化工作台与统一治理 Lint（权限 / RLS / @route）",
		Run:     runViz,
	})
}

func runViz(args []string) error {
	fs := flag.NewFlagSet("viz", flag.ContinueOnError)
	defaultRoot, _ := os.Getwd()

	root := fs.String("root", defaultRoot, "工作区根目录（包含一个或多个 AppKit 仓库）")
	explain := fs.String("explain", "", "按目标解释 domain.Operation 的静态绑定与运行时检查")
	domain := fs.String("domain", "", "配合 -explain 指定域仓库根目录")
	addr := fs.String("addr", "127.0.0.1:4317", "本地 HTTP 监听地址（默认仅 loopback）")
	lintAll := fs.Bool("lint", false, "运行工作区统一治理 Lint（权限一致性 + RLS + @route）并退出")
	lintRoutes := fs.Bool("lint-routes", false, "仅运行 @route 路由注释 Lint 并退出")
	lintRepo := fs.String("repo", "", "配合 -lint：按仓库或域名过滤（逗号分隔，如 shop,catalog）")
	lintChanged := fs.Bool("changed", false, "配合 -lint：增量模式（error 整文件检查，warning/advisory 按 git diff 行级 hunk 过滤）")
	lintCategory := fs.String("category", "", "配合 -lint：按类别过滤（permission,rls,route-doc,declaration）")
	failOn := fs.String("fail-on", "", "配合 -lint：非零退出阈值（none|error|warning）")
	includeInfo := fs.Bool("include-info", false, "配合 -lint：输出 info 级提示（如声明但未绑 HTTP 路由的权限）")
	includeExternal := fs.Bool("include-external", false, "配合 -lint：输出上游共享域 ($GOMODCACHE) 的 advisory 告警")
	noFix := fs.Bool("no-fix", false, "配合 -lint：精简文本输出，隐藏 fix 修复建议")
	strictLint := fs.Bool("strict", false, "配合 -lint/-lint-routes：存在 error 级告警时返回非零退出码")
	lintJSON := fs.Bool("json", false, "配合 -lint/-lint-routes/-explain 输出 JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *explain != "" || *domain != "" {
		if *lintAll || *lintRoutes || *domain == "" || *explain == "" || fs.NArg() != 0 {
			return fmt.Errorf("viz -root SYSTEM -domain DOMAIN -explain domain.Operation [-json]")
		}
		e, err := assembly.Explain(context.Background(), *root, *domain, *explain)
		if err != nil {
			if *lintJSON {
				if err := json.NewEncoder(os.Stdout).Encode(map[string]string{"error": err.Error()}); err != nil {
					return err
				}
				return &agentExit{code: 1}
			}
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		if !*lintJSON {
			enc.SetIndent("", "  ")
		}
		return enc.Encode(e)
	}
	if *lintAll {
		snap, err := viz.ScanWorkspace(*root)
		if err != nil {
			return fmt.Errorf("扫描工作区失败: %w", err)
		}
		var repos, cats []string
		if *lintRepo != "" {
			repos = strings.Split(*lintRepo, ",")
		}
		if *lintCategory != "" {
			cats = strings.Split(*lintCategory, ",")
		}
		rep := viz.BuildUnifiedLintReport(snap, viz.LintOptions{
			Repos:           repos,
			Categories:      cats,
			ChangedOnly:     *lintChanged,
			IncludeInfo:     *includeInfo,
			IncludeExternal: *includeExternal,
		})
		if *lintJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(rep)
		} else {
			fmt.Print(viz.FormatUnifiedLintText(rep, !*noFix))
		}
		threshold := *failOn
		if threshold == "" && *strictLint {
			threshold = "error"
		}
		if viz.ShouldFailLint(rep, threshold) {
			return &agentExit{code: 1}
		}
		return nil
	}

	if *lintRoutes {
		snap, err := viz.ScanWorkspace(*root)
		if err != nil {
			return fmt.Errorf("扫描工作区失败: %w", err)
		}
		rep := snap.RouteDocLint
		if *lintJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(rep)
		} else {
			for _, iss := range rep.Issues {
				fmt.Printf("%s/%s:%d: [%s] %s\n", iss.Repo, iss.File, iss.Line, iss.Rule, iss.Message)
			}
			fmt.Printf("\nroute-doc lint summary: %d/%d documented (%d%%), %d exempt, %d missing, %d invalid\n",
				rep.DocumentedRoutes, rep.TotalRoutes-rep.ExemptRoutes, rep.CoveragePct, rep.ExemptRoutes, rep.MissingRoutes, rep.InvalidRoutes)
		}
		if *strictLint && (rep.MissingRoutes > 0 || rep.InvalidRoutes > 0) {
			return &agentExit{code: 1}
		}
		return nil
	}

	return viz.Serve(*root, *addr)
}
