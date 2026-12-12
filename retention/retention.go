// Package retention wires optional, approved data retention into the generated
// PostgreSQL domain. Applications configure it through their v2 declaration.
package retention

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/internal/retention"
	"github.com/forgeplex/appkit/job"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Policy declares minimum retention windows, in 24-hour days. Zero retains
// indefinitely. Batch defaults to 100 and cannot exceed 500.
type Policy = retention.Policy

// Register installs the generated domain's single retention task. Relay
// behavior is independent. A missing or mismatched approval never deletes.
func Register(reg *appkit.Registry, pool *pgxpool.Pool, schema string, p Policy, log *slog.Logger) error {
	if err := p.Validate(schema); err != nil {
		return err
	}
	if pool == nil || pool.Config().MaxConns < 2 {
		return fmt.Errorf("retention: %s 需要至少两条数据库连接以便同时持锁和处理批次", schema)
	}
	reg.Worker("retention", job.Every(pool, job.Task{
		Name: schema + ".retention", Interval: time.Minute, Logger: log,
		Run: func(ctx context.Context) error { return retention.Cycle(ctx, pool, schema, p) },
	}))
	return nil
}
