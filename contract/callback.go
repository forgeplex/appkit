package contract

import (
	"context"

	"github.com/forgeplex/appkit/tx"
)

type transactionBarrier struct{}

// CallbackContext isolates a synchronous local callback inside the provider's
// transaction. The callback receives the same deadline, trace and call metadata,
// but no database handle, writer or caller credentials. Call still rejects
// nested service dispatch. Pass only an explicitly scoped capability separately.
// Outside a transaction the callback is rejected.
func CallbackContext(ctx context.Context) (context.Context, error) {
	if ctx == nil || !tx.HasTx(ctx) {
		return nil, errTxBoundary
	}
	scoped := tx.With(Firewall(ctx), transactionBarrier{})
	if tx.ReadsAllTenants(ctx) {
		scoped = tx.WithReadAllTenants(scoped)
	}
	return scoped, nil
}
