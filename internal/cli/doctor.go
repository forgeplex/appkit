package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"golang.org/x/mod/module"

	"github.com/forgeplex/appkit/internal/doctor"
	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/manifest"
)

func init() {
	register(Command{
		Name:    "doctor",
		Summary: "诊断私有仓库/工作区环境（GOPRIVATE、git 凭据、go.work、docker）",
		Run:     runDoctor,
	})
}

func runDoctor(args []string) error {
	return doctorCommand(args, os.Stdout)
}

func doctorCommand(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	dir := fs.String("dir", ".", "待诊断的仓库目录（无 go.mod 时只做全局检查）")
	prefix := fs.String("prefix", "github.com/forgeplex", "私有 module 前缀")
	modules := fs.Bool("modules", false, "仅离线核对根模块、嵌套契约和工具的实际版本来源")
	target := fs.String("target", "", "要求实际选择该正式版本，未知或不一致时退出 3（配合 -modules）")
	jsonOut := fs.Bool("json", false, "用 JSON 输出 -modules 结果")
	framework := fs.String("module", manifest.Framework, "要核对的 AppKit 模块路径（配合 -modules）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var checkTarget bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "target" {
			checkTarget = true
		}
	})
	if checkTarget && (!*modules || !frameworkpin.Release(*target)) {
		return fmt.Errorf("doctor -target 需要 -modules 和正式版本 vX.Y.Z")
	}
	if *modules {
		if module.CheckPath(*framework) != nil || fs.NArg() != 0 {
			return fmt.Errorf("doctor -modules 需要有效的 -module 模块路径，不接受位置参数")
		}
		report := doctor.CheckModules(*dir, *framework, Version())
		ok := !checkTarget || report.RequireVersion(*target)
		var err error
		if *jsonOut {
			err = json.NewEncoder(out).Encode(report)
		} else {
			err = report.WriteText(out)
		}
		if err == nil && !ok {
			return &agentExit{code: 3}
		}
		return err
	}
	if *jsonOut || *framework != manifest.Framework {
		return fmt.Errorf("doctor 的 -json 和 -module 需要同时指定 -modules")
	}

	checks := doctor.Run(doctor.Options{Dir: *dir, Prefix: *prefix})
	for _, c := range checks {
		mark := map[doctor.Status]string{doctor.OK: "✓", doctor.Warn: "!", doctor.Fail: "✗"}[c.Status]
		fmt.Fprintf(out, "%s %s：%s\n", mark, c.Name, c.Detail)
		if c.Fix != "" && c.Status != doctor.OK {
			fmt.Fprintf(out, "    修复: %s\n", c.Fix)
		}
	}
	if doctor.HasFailure(checks) {
		return fmt.Errorf("存在必须修复的环境问题（✗ 项）")
	}
	fmt.Fprintln(out, "环境就绪")
	return nil
}
