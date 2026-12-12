// gen 子命令薄壳：只做 flag 解析，实现全部在 internal/gen。
package cli

import (
	"context"
	"errors"
	"flag"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/gen"
)

func init() {
	register(Command{Name: "gen", Summary: "代码生成：gen app|contract|events|errors|wrap", Run: runGen})
}

func runGen(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: appkit gen <app|contract|events|errors|wrap> [flags]")
	}
	fs := flag.NewFlagSet("gen "+args[0], flag.ContinueOnError)
	switch args[0] {
	case "app":
		dir := fs.String("dir", ".", "应用仓库根目录")
		check := fs.Bool("check", false, "只比对应用受管文件，不写文件")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("gen app 不接受位置参数")
		}
		return assembly.Generate(context.Background(), *dir, *check)
	case "contract":
		in := fs.String("in", "", "输入 contract.yaml 文件")
		dir := fs.String("dir", "", "契约包输出目录")
		check := fs.Bool("check", false, "只检查生成物是否与契约一致，不写文件")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("gen contract 不接受位置参数（使用 -in 与 -dir）")
		}
		if *check {
			return gen.CheckContract(*in, *dir)
		}
		return gen.Contract(*in, *dir)
	case "events", "errors":
		in := fs.String("in", "", "输入 yaml 文件")
		out := fs.String("out", "", "输出 Go 文件")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if args[0] == "events" {
			return gen.Events(*in, *out)
		}
		return gen.Errors(*in, *out)
	case "wrap":
		src := fs.String("src", "", "契约接口所在包目录")
		iface := fs.String("iface", "", "接口名")
		system := fs.String("system", "", "系统名（span 命名与错误归属）")
		out := fs.String("out", "", "输出 Go 文件（与 -src 同包目录）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return gen.Wrap(*src, *iface, *system, *out)
	default:
		return errors.New("未知 gen 子命令 " + args[0] + "（可用: app|contract|events|errors|wrap）")
	}
}
