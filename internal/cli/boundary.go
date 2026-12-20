package cli

import (
	"flag"
	"fmt"
	"os"
	"strconv"

	"github.com/forgeplex/appkit/internal/boundary"
)

func init() {
	register(Command{Name: "boundary", Summary: "按受保护基线核对依赖、豁免、工具与受管文件", Run: runBoundary})
}

func runBoundary(args []string) error {
	f := flag.NewFlagSet("boundary", flag.ContinueOnError)
	var ctx boundary.Context
	base := f.String("base", "", "受保护的基线目录")
	candidate := f.String("candidate", "", "候选目录")
	f.StringVar(&ctx.Repository, "repository", "", "由受保护任务传入的仓库标识")
	f.StringVar(&ctx.BaseCommit, "base-commit", "", "基线完整 commit")
	f.StringVar(&ctx.ToolCommit, "tool-commit", "", "受保护工具的完整 commit")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("boundary 不接受位置参数")
	}
	r, err := boundary.CompareProjects(ctx, *base, *candidate, os.Getenv("APPKIT_BOUNDARY_PROJECTS"))
	if err != nil {
		return err
	}
	for _, item := range r.Inventory {
		fmt.Println("存量", strconv.Quote(item))
	}
	if len(r.Changes) == 0 {
		fmt.Println("未新增边界变更")
		return nil
	}
	for _, item := range r.Changes {
		fmt.Println("差异", strconv.Quote(item))
	}
	fmt.Println("本次摘要", r.Digest)
	if err := r.Require(os.Getenv("APPKIT_APPROVED_BOUNDARY")); err != nil {
		return err
	}
	fmt.Println("与外部提供的批准摘要一致")
	return nil
}
