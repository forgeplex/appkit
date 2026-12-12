package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/pgtx"
)

func init() {
	register(Command{
		Name:    "tenant-exempts",
		Summary: "生成租户豁免清单初稿：列出 schema 里须 TenantExempt 显式声明的无租户表",
		Run:     runTenantExempts,
	})
}

// runTenantExempts 连库 introspect schema，列出「没有 tenant_id 列、又不被认出
// 是基础设施表」的表——这些是严格校验（VerifyTenantRLS / VerifyTenantIsolation）
// 要求经 pgtx.TenantExempt 显式豁免的表。输出可直接粘贴进 module.go 的清单。
//
// 这是升级辅助工具：appkit v0.19.0 起 VerifyTenantRLS 走严格校验，存量域若
// 有未豁免的无租户业务表会启动即红；跑本子命令生成初稿，人工确认后填入。
func runTenantExempts(args []string) error {
	fs := flag.NewFlagSet("tenant-exempts", flag.ContinueOnError)
	dir := fs.String("dir", ".", "仓库根目录（须含 .appkit.yml）")
	dsn := fs.String("dsn", "", "Postgres 连接串，缺省取 $TEST_DATABASE_URL")
	schemaFlag := fs.String("schema", "", "schema 名，缺省取 .appkit.yml 的域")
	timeout := fs.Duration("timeout", 2*time.Minute, "introspect 超时")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *timeout <= 0 {
		return errors.New("tenant-exempts 不接受位置参数，且 -timeout 必须为正数")
	}

	cfg, err := archcheck.LoadConfig(*dir)
	if err != nil {
		return err
	}
	if cfg.Kind == archcheck.KindSystem {
		return errors.New("组合仓库没有租户 schema；tenant-exempts 面向租户域仓库")
	}
	schema := *schemaFlag
	if schema == "" {
		schema = cfg.Domain
	}
	if schema == "" {
		return errors.New("无法确定 schema：加 -schema 或在 .appkit.yml 里写明域")
	}

	if *dsn == "" {
		*dsn = os.Getenv("TEST_DATABASE_URL")
	}
	if *dsn == "" {
		return errors.New("缺少数据库连接串：加 -dsn 或设置 TEST_DATABASE_URL（本地可用 make dev-db 起一个）")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	pool, err := pgtx.NewPool(ctx, *dsn)
	if err != nil {
		return fmt.Errorf("连接数据库: %w", err)
	}
	defer pool.Close()

	candidates, err := pgtx.CandidateExemptTables(ctx, pool, schema)
	if err != nil {
		return err
	}

	if len(candidates) == 0 {
		fmt.Printf("schema %q 没有需要豁免的表——所有表要么带 tenant_id 挂策略，要么是 appkit 基础设施表。\n", schema)
		fmt.Println("若严格校验仍报「没有 tenant_id 也不在豁免清单」，说明有表刚建还没 introspect 到；重跑本命令。")
		return nil
	}

	fmt.Printf("schema %q 有 %d 张表须显式豁免（无 tenant_id 列、又不是基础设施表）。", schema, len(candidates))
	fmt.Println("逐张确认：确实全租户共用的填入清单；属于租户的补 tenant_id 列并用 pgtx.TenantPolicySQL 挂策略。")
	fmt.Println()
	fmt.Println("// 粘贴进 internal/module/module.go 的 Setup，作为 VerifyTenantRLS 的 opts：")
	if len(candidates) == 1 {
		fmt.Printf("pgtx.TenantExempt(%q)\n", candidates[0])
	} else {
		fmt.Println("pgtx.TenantExempt(")
		for i, name := range candidates {
			sep := ","
			if i == len(candidates)-1 {
				sep = ""
			}
			fmt.Printf("\t%q%s\n", name, sep)
		}
		fmt.Println(")")
	}
	fmt.Println()
	fmt.Println("提示：带 tenant_id 的表不能豁免（清单里出现会启动即红）；清单里写了不存在的表也会启动即红。")
	return nil
}
