package httpserver

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/forgeplex/appkit/contract/wire"
)

// Invocation is the bounded JSON transport used by generated V2 capability
// operations. Authorization precedes body reads. The generated Service checks
// the same scope again before calling the capability.
func Invocation[I, O any](log *slog.Logger, limitMiB int, check func(context.Context) error, call func(context.Context, I) (O, error)) http.Handler {
	if limitMiB < 1 || limitMiB > 64 || check == nil || call == nil {
		panic("invalid invocation binding")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := check(r.Context()); err != nil {
			WriteError(log, w, err)
			return
		}
		var input I
		if err := wire.ReadInvocation(r, &input, limitMiB); err != nil {
			WriteError(log, w, err)
			return
		}
		out, err := call(r.Context(), input)
		if err != nil {
			WriteError(log, w, err)
			return
		}
		writeEnvelope(w, http.StatusOK, out, nil, nil)
	})
}
