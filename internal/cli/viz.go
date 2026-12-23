// appkit viz —— 工作区架构可视化工作台与统一治理 Lint 子命令（实现见 internal/viz）。
package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/upgradeplan"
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
	upgrade := fs.Bool("upgrade", false, "只读列出指定模块的依赖顺序和契约 Go 包差异")
	events := fs.Bool("events", false, "只读核对指定域在宿主各目标的事件声明和订阅")
	var policy string
	fs.Func("event-policy", "配合 -events 使用经审阅的消费要求文件，未满足时失败", func(file string) error {
		if policy != "" || strings.TrimSpace(file) == "" {
			return fmt.Errorf("需要唯一的事件策略文件")
		}
		policy = file
		return nil
	})
	var opts upgradeOptions
	fs.Func("contract-root", "配合 -upgrade 指定独立契约的模块目录，可重复", func(dir string) error {
		if strings.TrimSpace(dir) == "" {
			return fmt.Errorf("契约目录不能为空")
		}
		opts.Contracts = append(opts.Contracts, dir)
		return nil
	})
	fs.StringVar(&opts.Target, "target", "", "配合 -upgrade 检查各模块声明的 AppKit 正式版本")
	fs.StringVar(&opts.baseline, "baseline", "", "配合 -upgrade 对比经审阅的原版报告")
	fs.BoolVar(&opts.strictNew, "strict-new", false, "配合 -upgrade -baseline，仅在有新增、证据降级或目标版本问题时返回 3")
	var domains []string
	fs.Func("domain", "配合 -explain 指定域仓库根目录，-events/-upgrade 可重复指定", func(dir string) error {
		if strings.TrimSpace(dir) == "" {
			return fmt.Errorf("域仓库路径不能为空")
		}
		domains = append(domains, dir)
		return nil
	})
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
	strictLint := fs.Bool("strict", false, "配合 -lint/-lint-routes 遇到 error 或 -upgrade 需复核时非零退出")
	lintJSON := fs.Bool("json", false, "配合 -lint/-lint-routes/-explain/-events/-upgrade 输出 JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	var upgradeFlag, rootFlag bool
	invalid := fs.NArg() != 0
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "upgrade", "domain", "strict", "json":
		case "root":
			rootFlag = true
		case "contract-root", "strict-new":
			upgradeFlag = true
		case "target", "baseline":
			upgradeFlag = true
			if strings.TrimSpace(f.Value.String()) == "" {
				invalid = true
			}
		default:
			invalid = true
		}
	})
	if *upgrade {
		if invalid || opts.strictNew && (*strictLint || opts.baseline == "") {
			return fmt.Errorf("viz -upgrade [-root MODULE] [-domain MODULE ...] [-contract-root DIR ...] [-target VERSION] [-baseline FILE] [-strict | -strict-new (需 -baseline)] [-json]")
		}
		opts.Roots = domains
		if rootFlag || len(opts.Contracts) == 0 {
			opts.Roots = append([]string{*root}, domains...)
		}
		return runUpgrade(os.Stdout, opts, *lintJSON, *strictLint)
	}
	if upgradeFlag {
		return fmt.Errorf("-target、-baseline、-contract-root 和 -strict-new 仅供 -upgrade 使用")
	}
	if policy != "" && !*events {
		return fmt.Errorf("-event-policy 必须配合 -events 使用")
	}
	if *events {
		invalid := len(domains) == 0 || fs.NArg() != 0
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "events", "root", "domain", "json", "event-policy":
			default:
				invalid = true
			}
		})
		if invalid {
			return fmt.Errorf("viz -events -root SYSTEM -domain DOMAIN [-domain DOMAIN ...] [-event-policy FILE] [-json]")
		}
		return runVizEvents(os.Stdout, *root, domains, *lintJSON, policy)
	}
	if *explain != "" || len(domains) > 0 {
		if *lintAll || *lintRoutes || len(domains) != 1 || *explain == "" || fs.NArg() != 0 {
			return fmt.Errorf("viz -root SYSTEM -domain DOMAIN -explain domain.Operation [-json]")
		}
		e, err := assembly.Explain(context.Background(), *root, domains[0], *explain)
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
			coverage := "n/a"
			if rep.TotalRoutes > rep.ExemptRoutes {
				coverage = fmt.Sprintf("%d/%d documented (%d%%)", rep.DocumentedRoutes, rep.TotalRoutes-rep.ExemptRoutes, rep.CoveragePct)
			}
			fmt.Printf("\nroute-doc lint summary: %s (%s), %d exempt, %d missing, %d invalid, %d unresolved sites\n",
				coverage, rep.Status, rep.ExemptRoutes, rep.MissingRoutes, rep.InvalidRoutes, rep.UnresolvedSites)
		}
		if *strictLint && (rep.MissingRoutes > 0 || rep.InvalidRoutes > 0) {
			return &agentExit{code: 1}
		}
		return nil
	}

	return viz.Serve(*root, *addr)
}

func runVizEvents(out io.Writer, root string, domains []string, asJSON bool, policy string) error {
	inv, err := viz.ScanEvents(context.Background(), root, domains)
	if err != nil {
		if !asJSON {
			return err
		}
		if err := json.NewEncoder(out).Encode(map[string]string{"error": err.Error()}); err != nil {
			return err
		}
		return &agentExit{code: 1}
	}
	if policy != "" {
		return reportEventPolicy(out, inv, policy, asJSON, time.Now())
	}
	if asJSON {
		return json.NewEncoder(out).Encode(inv)
	}
	_, err = io.WriteString(out, inv.Text())
	return err
}

type upgradeOptions struct {
	upgradeplan.Inputs
	baseline  string
	strictNew bool
}

func runUpgrade(out io.Writer, opts upgradeOptions, compact, strict bool) error {
	r, err := upgradeplan.Inspect(context.Background(), opts.Inputs)
	if err != nil {
		return err
	}
	if opts.baseline != "" {
		if err := r.Compare(opts.baseline); err != nil {
			return err
		}
	}
	enc := json.NewEncoder(out)
	if !compact {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(r); err != nil {
		return err
	}
	if strict && r.NeedsReview || opts.strictNew && r.NeedsNewReview() {
		return &agentExit{code: 3}
	}
	return nil
}
