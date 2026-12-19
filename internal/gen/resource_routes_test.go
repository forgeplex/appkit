package gen

import (
	"strings"
	"testing"
)

func TestReservedResourcePaths(t *testing.T) {
	for _, p := range []string{
		"GET /catalog/v1/items", "GET /catalog/v1/items/demo", "POST /catalog/v1/{resource}/dispatch",
		"PUT /catalog/{version}/items/123", "GET /{owner}/v1/{collection}/{key}", "HEAD /catalog/v1/items/{key}", "GET /catalog/v2/items/reports/summary",
		"POST /catalog/v2/items", "POST /catalog/v2/items/{sku}/actions/approve",
		"PUT /catalog/v2/items/{key}", "PATCH /catalog/v2/items/{key}", "DELETE /catalog/v2/items/{key}",
		"GET /catalog/v1/items/{id}/export", "POST /catalog/v1/items/{id}/actions/approve",
		"GET /catalog/v1/items/{id}/content", "POST /catalog/v1/webhooks/{provider}",
		"HEAD /catalog/v1/items/1/export", "POST /catalog/v1/items/arbitrary",
		"POST /catalog/v1/items/{action}", "POST /catalog/v1/{collection}/{id}/approve",
		"DELETE /catalog/v1/items/{id}/draft", "PUT /catalog/v1/items/{id}/revision",
		"PATCH /catalog/v1/items/{id}/flags", "OPTIONS /catalog/v1/items/{id}/export",
		"POST /catalog/v1/pauses/signal", "POST /catalog/v1/pauses/dispatch", "POST /catalog/v1/pauses/handshake",
		"POST /catalog/v1/pauses/invoke", "POST /catalog/v1/pauses/search", "POST /catalog/v1/pauses/inspect",
		"POST /catalog/v1/pauses/redeem", "POST /catalog/v1/pauses/intake",
	} {
		for _, b := range []Binding{{Pattern: p, Public: true}, {Pattern: p, Permission: "catalog:manage"}, {Pattern: p, Internal: true}, {Pattern: p, Scheme: "signed", Policy: "webhook"}} {
			if err := CheckProtocols([]Protocol{{Name: "Export", Routes: []Binding{b}}}, nil, "catalog"); err == nil || !strings.Contains(err.Error(), "受管资源路径") {
				t.Errorf("%+v: %v", b, err)
			}
		}
	}
	for _, p := range []string{"GET /catalog/protocol/v1/items/{id}/content", "POST /catalog/protocol/v1/webhooks/{provider}", "GET /catalog/changes/stream", "POST /stream/{id}/close", "GET /files/{id}/content"} {
		if resourcePattern(p) {
			t.Error(p)
		}
	}
	for _, v := range []string{"invoke", "signal", "dispatch", "handshake", "redeem", "inspect"} {
		o := Operation{Action: "action." + v, Resource: "catalog/v1/items"}
		if err := o.route("catalog"); err == nil {
			t.Error(v)
		}
	}
}
