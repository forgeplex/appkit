package pgtx

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/forgeplex/appkit/tx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var notificationName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// Notify sends a transient, non-durable signal. Within a transaction it is
// delivered only after commit, using the exact caller's writer. This is not a
// durable event transport. Durable events must use Outbox.
func Notify(ctx context.Context, pool *pgxpool.Pool, channel, payload string) error {
	if ctx == nil || pool == nil || !notificationName.MatchString(channel) {
		return errors.New("pgtx: invalid notification channel or pool")
	}
	const stmt = `SELECT pg_notify($1,$2)`
	if tx.HasTx(ctx) || ctx.Value(scopeKey{}) != nil {
		_, err := Bound(ctx, pool).Exec(ctx, stmt, channel, payload)
		return err
	}
	_, err := pool.Exec(ctx, stmt, channel, payload)
	return err
}

// ReceiveNotifications owns a single dedicated session up to cancellation or
// connection loss. The session is discarded rather than returned while LISTEN
// is active. The callback receives only the payload, never a connection.
func ReceiveNotifications(ctx context.Context, pool *pgxpool.Pool, channel string, receive func(string)) error {
	if ctx == nil || tx.HasTx(ctx) || ctx.Value(scopeKey{}) != nil || pool == nil || receive == nil || !notificationName.MatchString(channel) {
		return errors.New("pgtx: invalid notification subscription")
	}
	c, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer func() {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = c.Hijack().Close(stop)
	}()
	if _, err := c.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		return err
	}
	for {
		n, err := c.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if n.Channel == channel {
			receive(n.Payload)
		}
	}
}
