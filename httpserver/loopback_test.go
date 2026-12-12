package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestLoopback(t *testing.T) {
	if l, err := OpenLoopback(t.Context(), nil); err == nil || l != nil {
		t.Fatal("accepted default mux")
	}
	for i := 0; i < 3; i++ {
		l, err := OpenLoopback(t.Context(), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
		if err != nil {
			t.Fatal(err)
		}
		url := fmt.Sprintf("http://127.0.0.1:%d/", l.Port())
		client := &http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		if i > 0 {
			r, err := client.Get(url)
			if err != nil {
				t.Fatal(err)
			}
			r.Body.Close()
			if r.StatusCode != 204 {
				t.Fatal(r.Status)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err = l.Shutdown(ctx)
		cancel()
		if err != nil || l.Shutdown(t.Context()) != nil {
			t.Fatal(err)
		}
		if r, err := client.Get(url); err == nil {
			r.Body.Close()
			t.Fatal("listener survived shutdown")
		}
	}
}
