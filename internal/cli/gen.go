// gen 子命令薄壳，装配、sqlc 与契约生成分别由对应实现负责。
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/pgtx"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/scaffold"
)

func init() {
	register(Command{Name: "gen", Summary: "代码生成：gen app|tenant|sqlc|contract|events|errors|wrap", Run: runGen})
}

func runGen(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: appkit gen <app|tenant|sqlc|contract|events|errors|wrap> [flags]")
	}
	fs := flag.NewFlagSet("gen "+args[0], flag.ContinueOnError)
	switch args[0] {
	case "tenant":
		dir := fs.String("dir", ".", "v2 租户域根目录")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("gen tenant 不接受位置参数")
		}
		cfg, err := archcheck.LoadConfig(*dir)
		if err != nil {
			return err
		}
		if cfg.Project == nil || !cfg.Project.Tenant {
			return errors.New("gen tenant 只能用于 tenant: true 的 v2 域")
		}
		sql, err := pgtx.TenantLayout(cfg.Project.Layout).PolicySQL(cfg.Domain)
		if err != nil {
			return err
		}
		_, err = fmt.Print(pgtx.TenantScopeSQL(cfg.Domain) + sql)
		return err
	case "sqlc":
		dir := fs.String("dir", ".", "v2 数据库域根目录")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("gen sqlc 不接受位置参数")
		}
		return scaffold.GenerateSQLC(context.Background(), *dir)
	case "app":
		dir := fs.String("dir", ".", "应用仓库根目录")
		inspect := fs.Bool("inspect-migration", false, "只读盘点迁移前后的 HTTP 入口，输出 JSON")
		compare := fs.String("compare", "", "配合 -inspect-migration 指定候选应用目录")
		compareDomain := fs.String("compare-domain", "", "配合 -inspect-migration 指定候选宿主对应的域目录")
		target := fs.String("target", "", "配合 -export 指定独立目标名")
		domain := fs.String("domain", "", "配合 -export 指定域工作副本，配合宿主迁移或盘点指定旧域工作副本")
		export := fs.String("export", "", "输出本目标完整 HTTP 绑定的 openapi 或 go 契约")
		migrateHTTP := fs.Bool("migrate-http", false, "预览 System 手写 HTTP 注册迁移，配合 -apply DIGEST 写入")
		tags := fs.String("tags", "", "-migrate-http 的额外 Go 构建标签，逗号分隔")
		syntax := fs.Bool("migrate-syntax", false, "预览域根 contract/contract.yaml 或旧 .appkit 的语法迁移，配合 -apply DIGEST 写入")
		candidate := fs.String("migrate", "", "预览独立域的候选文件，或配合 -domain 预览宿主候选目录")
		apply := fs.String("apply", "", "指定迁移预览返回的计划摘要")
		format := fs.Bool("fmt", false, "只格式化受管 DSL 声明，可配合 -check")
		check := fs.Bool("check", false, "只比对应用受管文件，不写文件")
		var report *string
		fs.Func("report", "配合 -check 列出全部差异（text 或 json）", func(value string) error {
			// Validate below so flag does not echo arbitrary input on errors.
			report = &value
			return nil
		})
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		// Presence matters. Even -compare="" or -inspect-migration=false
		// must never fall through to the default (writing) generator.
		inspection, invalid, syntaxMode, httpMode := false, false, false, false
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "migrate-http", "tags":
				httpMode = true
			case "migrate-syntax":
				syntaxMode = true
			case "inspect-migration", "compare", "compare-domain":
				inspection = true
			case "dir", "domain":
			default:
				invalid = true
			}
			if f.Value.String() == "" {
				invalid = true
			}
		})
		if httpMode {
			valid := *migrateHTTP && fs.NArg() == 0
			fs.Visit(func(f *flag.Flag) {
				if (f.Name != "migrate-http" && f.Name != "dir" && f.Name != "tags" && f.Name != "apply") || f.Value.String() == "" {
					valid = false
				}
			})
			if !valid {
				return fmt.Errorf("gen app -migrate-http [-dir DIR] [-tags TAGS] [-apply DIGEST]")
			}
			ctx := context.Background()
			plan, err := assembly.PlanHTTPMigration(ctx, *dir, *tags)
			if err != nil {
				return err
			}
			return applyMigration(ctx, *dir, plan, *apply, os.Stdout)
		}
		if syntaxMode {
			valid := *syntax && fs.NArg() == 0
			fs.Visit(func(f *flag.Flag) {
				if (f.Name != "migrate-syntax" && f.Name != "dir" && f.Name != "apply") || f.Value.String() == "" {
					valid = false
				}
			})
			if !valid {
				return fmt.Errorf("gen app -migrate-syntax [-dir DIR] [-apply DIGEST]")
			}
			ctx := context.Background()
			m, err := assembly.PlanSyntaxMigration(ctx, *dir)
			if err != nil {
				return err
			}
			return applyMigration(ctx, *dir, m, *apply, os.Stdout)
		}
		if inspection {
			if !*inspect || invalid || fs.NArg() != 0 || (*compareDomain != "" && (*domain == "" || *compare == "")) {
				return errors.New("用法: gen app -inspect-migration -dir BASE [-domain DOMAIN] [-compare NEXT [-compare-domain NEXT_DOMAIN]]")
			}
			preview, err := assembly.InspectMigration(context.Background(), *dir, *domain, *compare, *compareDomain)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(preview)
		}
		if report != nil && (!*check || *format || (*report != "text" && *report != "json")) {
			return fmt.Errorf("用法: gen app -check -report text|json")
		}
		if fs.NArg() != 0 {
			return errors.New("gen app 不接受位置参数")
		}
		if *candidate != "" && *domain != "" && *target == "" && *export == "" && !*format && !*check {
			ctx := context.Background()
			m, err := assembly.PlanHostMigration(ctx, *dir, *domain, *candidate)
			if err != nil {
				return err
			}
			return applyMigration(ctx, *dir, m, *apply, os.Stdout)
		}
		if *target != "" || *domain != "" || *export != "" {
			if *target == "" || *domain == "" || *export == "" || *candidate != "" || *apply != "" || *format || *check {
				return fmt.Errorf("gen app -dir SYSTEM -domain DOMAIN -target NAME -export go|openapi")
			}
			data, err := assembly.ExportTarget(context.Background(), *dir, *domain, *target, *export)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(data)
			return err
		}
		if *candidate != "" || *apply != "" {
			if *candidate == "" || *format || *check {
				return fmt.Errorf("gen app -migrate FILE [-apply DIGEST]")
			}
			return migrateDomain(context.Background(), *dir, *candidate, *apply, os.Stdout)
		}
		if *format {
			return assembly.FormatSources(context.Background(), *dir, *check)
		}
		if report != nil {
			return reportGeneration(context.Background(), *dir, *report, os.Stdout)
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
		return errors.New("未知 gen 子命令 " + args[0] + "（可用: app|tenant|sqlc|contract|events|errors|wrap）")
	}
}
