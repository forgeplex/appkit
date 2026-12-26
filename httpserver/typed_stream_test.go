package httpserver

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/forgeplex/appkit/apperr"
)

type typedMessage struct {
	Text string `json:"text" validate:"min_length=2"`
}

func TestTypedSSEHandler(t *testing.T) {
	h := NewTypedSSEHandler(nil, nil, func(ctx context.Context, in typedMessage, emit func(typedMessage) error) error {
		if err := emit(in); err != nil {
			return err
		}
		if err := emit(typedMessage{}); !apperr.Is(err, "INVALID_OUTPUT") {
			t.Errorf("invalid output: %v", err)
		}
		return emit(typedMessage{"done"})
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"text":"hi"}`)))
	if !w.Flushed || w.Header().Get("Content-Type") != "text/event-stream" || w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("Connection") != "keep-alive" || w.Body.String() != "data: {\"text\":\"hi\"}\n\ndata: {\"text\":\"done\"}\n\n" {
		t.Fatal(w)
	}
	for _, body := range []string{`{"text":"a"}`, "{"} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != 422 || w.Flushed {
			t.Fatal(w)
		}
	}
}

func TestTypedSSECancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := NewTypedSSEHandler(nil, func(r *http.Request) (typedMessage, error) {
		return typedMessage{r.URL.Query().Get("text")}, nil
	}, func(ctx context.Context, in typedMessage, emit func(typedMessage) error) error {
		cancel()
		if err := emit(in); err != context.Canceled {
			t.Fatalf("emit after cancellation: %v", err)
		}
		return ctx.Err()
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/?text=ok", nil))
	if !w.Flushed || w.Body.Len() != 0 || ctx.Err() == nil {
		t.Fatal(w)
	}
}

func TestTypedWSHandler(t *testing.T) {
	h := NewTypedWSHandler(nil, func(ctx context.Context, recv <-chan typedMessage, send func(typedMessage) error) error {
		for in := range recv {
			if in.Text == "bad" {
				return send(typedMessage{})
			}
			if err := send(in); err != nil {
				return err
			}
		}
		return nil
	})

	for _, tc := range []struct {
		raw    string
		status websocket.StatusCode
	}{
		{`{"text":"a"}`, websocket.StatusPolicyViolation},
		{`{"text":"hello","extra":"nope"}`, websocket.StatusPolicyViolation},
		{`{"text":"bad"}`, websocket.StatusInternalError},
	} {
		server, client := net.Pipe()
		defer client.Close()
		if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		go h.ServeHTTP(takeoverWriter{httptest.NewRecorder(), server}, req)

		// Short masked text frames with an all-zero mask over the in-memory pipe.
		for _, msg := range []string{`{"text":"hello"}`, tc.raw} {
			if _, err := client.Write(append([]byte{0x81, 0x80 | byte(len(msg)), 0, 0, 0, 0}, msg...)); err != nil {
				t.Fatal(err)
			}
			var header [2]byte
			if _, err := io.ReadFull(client, header[:]); err != nil {
				t.Fatal(err)
			}
			payload := make([]byte, header[1])
			if _, err := io.ReadFull(client, payload); err != nil {
				t.Fatal(err)
			}
			if msg == `{"text":"hello"}` {
				if header[0] != 0x81 || string(payload) != msg {
					t.Fatalf("unexpected echo %x %s", header, payload)
				}
			} else if header[0] != 0x88 || len(payload) < 2 || websocket.StatusCode(binary.BigEndian.Uint16(payload)) != tc.status {
				t.Fatalf("unexpected close %x %x", header, payload)
			}
		}
	}
}

func TestTypedWSHandlerConcurrentSend(t *testing.T) {
	h := NewTypedWSHandler(nil, func(ctx context.Context, recv <-chan typedMessage, send func(typedMessage) error) error {
		in, ok := <-recv
		if !ok {
			return nil
		}
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- send(in)
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				return err
			}
		}
		return nil
	})
	server, client := net.Pipe()
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	go h.ServeHTTP(takeoverWriter{httptest.NewRecorder(), server}, req)

	msg := `{"text":"hello"}`
	if _, err := client.Write(append([]byte{0x81, 0x80 | byte(len(msg)), 0, 0, 0, 0}, msg...)); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		var header [2]byte
		if _, err := io.ReadFull(client, header[:]); err != nil {
			t.Fatal(err)
		}
		payload := make([]byte, header[1])
		if _, err := io.ReadFull(client, payload); err != nil {
			t.Fatal(err)
		}
		if header[0] != 0x81 || string(payload) != msg {
			t.Fatalf("unexpected frame %x %s", header, payload)
		}
	}
}
