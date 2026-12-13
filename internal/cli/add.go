package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/workspace"
)

func init() {
	register(Command{Name: "add", Summary: "为已声明的普通操作生成业务文件、测试与装配", Run: runAdd})
}

func runAdd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: appkit add <操作名> [-dir 目录]")
	}
	f := flag.NewFlagSet("add", flag.ContinueOnError)
	dir := f.String("dir", ".", "项目目录")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("add 只接受一个操作名")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	plan, err := assembly.PlanAdd(ctx, *dir, args[0])
	if err != nil {
		return err
	}
	_, err = workspace.Apply(ctx, *dir, plan)
	return err
}
