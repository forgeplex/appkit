// appkit check —— 架构检查子命令的薄注册壳，全部实现见 internal/archcheck。
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/scaffold"
	"github.com/forgeplex/appkit/ruleset"
)

func init() {
	register(Command{
		Name:    "check",
		Summary: "架构检查：go.mod 依赖 / import 边界 / SQL 跨 schema / 迁移序号 / 规则集漂移",
		Run:     runCheck,
	})
}

func runCheck(args []string) error {
	return checkProject(args, os.Stdout)
}

func checkProject(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	machine := fs.Bool("json", false, "输出带规则编号的 JSON 诊断")
	preview := fs.Bool("preview-error-baseline", false, "仅输出候选 AK021 存量 JSON，供审阅后保存")
	var roles string
	fs.Func("module-roles", "启用严格模块边界及已登记的宿主身份检查，指定由独立维护者提供的角色清单", func(value string) error {
		if value == "" || roles != "" {
			return fmt.Errorf("请指定一份非空的角色清单路径")
		}
		roles = value
		return nil
	})
	dir := fs.String("dir", ".", "仓库根目录（须含 .appkit.yml）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("check 不接受位置参数")
	}
	failure := func(id, path string, err error) error {
		if !*machine {
			return err
		}
		return reportCheck(out, true, []archcheck.Violation{{RuleID: id, File: path, Msg: err.Error()}}, nil)
	}
	cfg, err := archcheck.LoadConfig(*dir)
	if err != nil {
		return failure(archcheck.Declaration, ".appkit.yml", err)
	}
	if roles != "" {
		data, err := os.ReadFile(roles)
		if err != nil {
			return failure(archcheck.ModuleBoundary, roles, err)
		}
		cfg.Roles, err = manifest.ParseModuleRoles(data, cfg.Project)
		if err != nil {
			return failure(archcheck.ModuleBoundary, roles, err)
		}
	}
	if *preview {
		if *machine || cfg.Roles != nil || cfg.Kind != archcheck.KindDomain {
			return fmt.Errorf("-preview-error-baseline 仅支持域，独立输出 JSON，不能与 -json 或 -module-roles 组合")
		}
		// A preview collects all confirmed differences, even when the
		// current baseline is missing. Never silently grant an exception.
		cfg.Project.ErrorCodes = "strict"
	}
	vs, advice, err := archcheck.RunWithAdvice(*dir, cfg)
	if err != nil {
		var cause *archcheck.CheckError
		if errors.As(err, &cause) {
			return failure(cause.ID, ".", err)
		}
		return err
	}
	if err := checkRuleset(*dir, cfg.Kind); err != nil {
		vs = append(vs, archcheck.Violation{RuleID: archcheck.RuleDrift, File: ".", Msg: err.Error()})
	}
	if *preview {
		return archcheck.PreviewErrorBaseline(out, vs)
	}
	if len(vs) == 0 {
		if err := scaffold.CheckSQLC(context.Background(), *dir, cfg.Project); err != nil {
			vs = append(vs, archcheck.Violation{RuleID: archcheck.SQLC, File: "internal/postgres/sqlc", Msg: err.Error()})
		}
	}
	return reportCheck(out, *machine, vs, advice)
}

// checkRuleset 比对物化规则集。组合仓库不物化规则集（ruleset 只覆盖域仓库），跳过。
// 配置缺失同样算漂移——缺失意味着 lint 压根没在跑，比内容改动更该拦。
func checkRuleset(dir, kind string) error {
	if kind == archcheck.KindSystem {
		return nil
	}
	return ruleset.Check(dir, Version())
}
