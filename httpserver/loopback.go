package httpserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

// Loopback is a private, ephemeral IPC adapter. It cannot expose a business
// listener, choose a bind address, register routes, or share the service mux.
type Loopback struct {
	server *http.Server
	port   int
	done   chan struct{}
	once   sync.Once
	err    error
}

// OpenLoopback starts a fixed IPv4 loopback listener for a child process.
// The caller must call Shutdown when the child exits.
func OpenLoopback(ctx context.Context, h http.Handler) (*Loopback, error) {
	if h == nil {
		return nil, errors.New("httpserver: loopback needs a handler")
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	l := &Loopback{server: &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}, port: ln.Addr().(*net.TCPAddr).Port, done: make(chan struct{})}
	go func() {
		defer close(l.done)
		if err := l.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			l.err = err
		}
	}()
	return l, nil
}

func (l *Loopback) Port() int { return l.port }

// Shutdown drains requests until the deadline and closes lingering sockets.
// Returning only after Serve exits also handles a concurrent early shutdown.
func (l *Loopback) Shutdown(ctx context.Context) error {
	l.once.Do(func() {
		err := l.server.Shutdown(ctx)
		if err != nil {
			err = l.server.Close()
		}
		<-l.done
		l.err = errors.Join(l.err, err)
	})
	return l.err
}
