package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/retention"
	"github.com/forgeplex/appkit/internal/workspace"
	"github.com/jackc/pgx/v5/pgxpool"
)

func init() {
	register(Command{Name: "retention", Summary: "预览、暂停、批准保留策略或回读归档", Run: func(args []string) error {
		return runRetention(args, os.Stdout)
	}})
}

func runRetention(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法: appkit retention <preview|pause|resume|restore> [flags]")
	}
	action := args[0]
	f := flag.NewFlagSet("retention "+action, flag.ContinueOnError)
	dir := f.String("dir", ".", "v2 领域项目目录")
	var reason, digest, kind, key string
	switch action {
	case "preview":
	case "pause", "resume":
		f.StringVar(&reason, "reason", "", "操作依据")
		if action == "resume" {
			f.StringVar(&digest, "digest", "", "预览时确认的策略摘要")
		}
	case "restore":
		f.StringVar(&kind, "kind", "", "audit、dead_letter 或 control")
		f.StringVar(&key, "id", "", "归档引用")
	default:
		return errors.New("未知 retention 操作")
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || action == "resume" && digest == "" {
		return errors.New("不支持位置参数，resume 必须提供 -digest")
	}
	data, _, err := workspace.ReadFile(*dir, ".appkit.yml", 8<<20)
	if err != nil {
		return err
	}
	p, err := manifest.ParseV2(data)
	if err != nil {
		return err
	}
	if p == nil || !p.Postgres || p.Kind != "domain" {
		return errors.New("需要 v2 PostgreSQL 领域项目")
	}
	// A rollback must not disable the ability to pause or read prior evidence.
	var policy retention.Policy
	if p.Retention != nil {
		policy = *p.Retention
	} else if action == "resume" || action == "preview" {
		return errors.New("项目没有 retention 声明")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := retentionPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	enc := json.NewEncoder(out)
	switch action {
	case "preview":
		result, err := retention.Inspect(ctx, pool, p.Domain, policy)
		if err != nil {
			return err
		}
		return enc.Encode(result)
	case "restore":
		data, err := retention.Restore(ctx, pool, p.Domain, kind, key)
		if err != nil {
			return err
		}
		return enc.Encode(data)
	default:
		if err := retention.SetApproval(ctx, pool, p.Domain, policy, digest, reason); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s %s ok\n", p.Domain, action)
		return err
	}
}

func retentionPool(ctx context.Context) (*pgxpool.Pool, error) {
	dsn := os.Getenv("APPKIT_RETENTION_URL")
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("请用 APPKIT_RETENTION_URL 显式指定运维连接")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("运维连接配置无效")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, errors.New("无法连接保留策略目标，请核对连接和身份")
	}
	return pool, nil
}
