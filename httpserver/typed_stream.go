package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/tx"
)

// NewTypedSSEHandler streams validated JSON events. The producer must respect
// context cancellation and emit serially before returning.
func NewTypedSSEHandler[Req, Event any](log *slog.Logger, decode func(*http.Request) (Req, error), fn func(context.Context, Req, func(Event) error) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Req
		var err error
		if decode != nil {
			req, err = decode(r)
		} else {
			switch r.Method {
			case http.MethodPost, http.MethodPut, http.MethodPatch:
				req, err = decodeSSERequest[Req](w, r, wire.FieldLimit)
			}
		}
		if err == nil {
			err = wire.ValidateStruct(req)
		}
		if err != nil {
			apperr.WriteProblem(w, err)
			return
		}
		ctx := r.Context()
		controller := http.NewResponseController(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		if ctx.Err() != nil || controller.Flush() != nil {
			return
		}
		emit := func(ev Event) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := wire.ValidateOutput(ev); err != nil {
				return err
			}
			frame, err := marshalSSEEvent(SSEEvent[Event]{Data: ev})
			if err != nil {
				return err
			}
			if _, err = io.WriteString(w, frame); err != nil {
				return err
			}
			return controller.Flush()
		}
		if err := fn(ctx, req, emit); err != nil && ctx.Err() == nil && log != nil {
			log.ErrorContext(ctx, "SSE stream failed", "code", apperr.From(err).Code())
		}
	})
}

// NewTypedWSHandler exchanges one JSON object per text message. Supply at
// most one set of WebSocket accept options.
func NewTypedWSHandler[In, Out any](log *slog.Logger, fn func(context.Context, <-chan In, func(Out) error) error, opts ...websocket.AcceptOptions) http.Handler {
	var options *websocket.AcceptOptions
	if len(opts) > 1 {
		panic("httpserver: multiple WebSocket accept options")
	}
	if len(opts) == 1 {
		options = &opts[0]
	}
	inRule, err := wire.ParseTagRule(reflect.TypeFor[In](), "", "", "")
	if err != nil || inRule.Fields == nil {
		panic("httpserver: invalid WebSocket input contract")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tx.HasTx(r.Context()) {
			apperr.WriteProblem(w, apperr.InvalidArgument("WebSocket handler must not run inside a database transaction"))
			return
		}
		expiresAt, hasExpiry := appkit.IdentityExpiryFrom(r.Context())
		if hasExpiry && !expiresAt.After(time.Now()) {
			apperr.WriteProblem(w, apperr.Unauthenticated("WebSocket credential is expired"))
			return
		}
		conn, err := websocket.Accept(w, r, options)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(wire.FieldLimit)
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		if hasExpiry {
			go func() {
				timer := time.NewTimer(time.Until(expiresAt))
				defer timer.Stop()
				select {
				case <-ctx.Done():
				case <-timer.C:
					_ = conn.Close(websocket.StatusPolicyViolation, "credential expired")
					cancel()
				}
			}()
		}
		recv := make(chan In)
		var writeMu sync.Mutex
		go func() {
			defer close(recv)
			defer cancel()
			for {
				kind, data, err := conn.Read(ctx)
				if err != nil {
					return
				}
				var in *In
				if kind != websocket.MessageText {
					_ = conn.Close(websocket.StatusPolicyViolation, "invalid input")
					return
				}
				if _, err := wire.DecodeFields(data, inRule.Fields); err != nil {
					_ = conn.Close(websocket.StatusPolicyViolation, "invalid input")
					return
				}
				if json.Unmarshal(data, &in) != nil || in == nil || wire.ValidateStruct(*in) != nil {
					_ = conn.Close(websocket.StatusPolicyViolation, "invalid input")
					return
				}
				select {
				case recv <- *in:
				case <-ctx.Done():
					return
				}
			}
		}()
		send := func(out Out) error {
			if err := wire.ValidateOutput(out); err != nil {
				return err
			}
			data, err := json.Marshal(out)
			if err != nil {
				return err
			}
			writeMu.Lock()
			defer writeMu.Unlock()
			wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
			defer wcancel()
			return conn.Write(wctx, websocket.MessageText, data)
		}
		err = fn(ctx, recv, send)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if log != nil {
				log.ErrorContext(ctx, "WebSocket stream failed", "code", apperr.From(err).Code())
			}
			_ = conn.Close(websocket.StatusInternalError, "stream failed")
			return
		}
		_ = conn.Close(websocket.StatusNormalClosure, "")
	})
}
