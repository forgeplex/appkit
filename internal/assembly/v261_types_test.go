package assembly

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestV261TypedAdapterScalarsCustomJSONArraysAndUnionsRuntime(t *testing.T) {
	dir := t.TempDir()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", root)))
	config := `version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop:
    mode: embedded
    http:
      default:
        services: [{service: internal/web, module: web}]
adapters:
  transport: [internal/web]
`
	write(t, dir, declaration, []byte(config))
	write(t, dir, "http/web.appkit", []byte(`syntax = "v2"

type SyncReq struct {
    ConnectionID string          `+"`json:\"connectionId\"`"+`
    Limit        *int            `+"`json:\"limit,omitempty\" validate:\"min=1,max=100\"`"+`
    DryRun       *bool           `+"`json:\"dryRun,omitempty\"`"+`
    Meta         json.RawMessage `+"`json:\"meta,omitempty\" validate:\"max_bytes=1024,nullable\"`"+`
}

type OrderItem struct {
    OrderID   string          `+"`json:\"orderId\"`"+`
    SKU       string          `+"`json:\"SKU\"`"+`
    Processed int             `+"`json:\"processed\" validate:\"min=0\"`"+`
    Active    bool            `+"`json:\"active\"`"+`
    Ratio     float64         `+"`json:\"ratio\" validate:\"min=0,max=1\"`"+`
    Note      string          `+"`json:\"note\" validate:\"allow_empty\"`"+`
    Approval  *ApprovalInfo   `+"`json:\"approval,omitempty\" validate:\"nullable\"`"+`
    Metadata  json.RawMessage `+"`json:\"metadata,omitempty\" validate:\"max_bytes=4096,nullable\"`"+`
}

type ApprovalInfo struct {
    Approver string `+"`json:\"approver\"`"+`
}

type OrderPage struct {
    Total int         `+"`json:\"total\"`"+`
    Items []OrderItem `+"`json:\"items\" validate:\"max_items=50\"`"+`
}

type SearchQuery struct {
    IncludeTotals *bool `+"`json:\"include_totals,omitempty\"`"+`
}

@server (adapter: "internal/web" prefix: /v1)
service Orders {
    @doc "同步订单并返回计数"
    @public
    @handler Sync
    post /connections/{connectionId}/sync (SyncReq) returns (json OrderItem) {
        connectionId = path.connectionId
        ...
    }

    @doc "顶层数组返回"
    @public
    @handler List
    get /orders returns (json []OrderItem)

    @doc "同状态码返回数组或分页对象"
    @public
    @handler Search
    get /orders/search (SearchQuery) returns {
        200 (json []OrderItem | json OrderPage)
        403 (empty)
    }

    @doc "下载 CSV"
    @public
    @handler Download
    get /orders/export returns (binary "text/csv")

    @doc "登录跳转"
    @public
    @handler Callback
    get /auth/callback returns {
        303 (redirect)
    }

    @doc "第三方透传"
    @public
    @handler Webhook
    post /partner/webhook returns (passthrough)
}
`))
	write(t, dir, "internal/web/handler.go", []byte(`package web

import (
	"context"
	"encoding/json"
	"net/http"
)

type Handler struct{}

func NewHandler() *Handler { return &Handler{} }

func (h *Handler) Sync(_ context.Context, in SyncReq) (OrderItem, error) {
	processed := 0
	if in.Limit != nil {
		processed = *in.Limit
	}
	active := false
	if in.DryRun != nil {
		active = *in.DryRun
	}
	return OrderItem{
		OrderID:   "ord-" + in.ConnectionID,
		SKU:       "SKU-1",
		Processed: processed,
		Active:    active,
		Ratio:     0.5,
		Note:      "",
		Metadata:  in.Meta,
	}, nil
}

func (h *Handler) List(_ context.Context) ([]OrderItem, error) {
	return []OrderItem{{
		OrderID:   "ord-1",
		SKU:       "SKU-1",
		Processed: 0,
		Active:    false,
		Ratio:     0.25,
		Note:      "",
		Metadata:  json.RawMessage(`+"`{\"k\":1}`"+`),
	}}, nil
}

func (h *Handler) Search(_ context.Context, in SearchQuery) (OrdersSearchResponse, error) {
	item := OrderItem{OrderID: "ord-1", SKU: "SKU-1", Processed: 2, Active: true, Ratio: 1, Note: ""}
	if in.IncludeTotals != nil && *in.IncludeTotals {
		return OrdersSearchResponse{Status200OrderPage: &OrderPage{Total: 1, Items: []OrderItem{item}}}, nil
	}
	list := []OrderItem{item}
	return OrdersSearchResponse{Status200OrderItemList: &list}, nil
}

func (h *Handler) Download(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/csv")
	w.WriteHeader(200)
	_, _ = w.Write([]byte("id,sku\n1,SKU-1\n"))
}

func (h *Handler) Callback(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Location", "/app")
	w.Header().Set("Set-Cookie", "sid=abc")
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(303)
	_, _ = w.Write([]byte("<html>ok</html>"))
}

func (h *Handler) Webhook(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(200)
	_, _ = w.Write([]byte("<ok/>"))
}
`))
	write(t, dir, "cmd/shop/program.go", []byte("package main\nimport \"context\"\nfunc execute(context.Context, []string) error { return nil }\n"))
	write(t, dir, "cmd/shop/runtime_test.go", []byte(`package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit"
	"example.org/shop/internal/web"
)

func TestV261RuntimeTypedHandlersAndBoundaries(t *testing.T) {
	mod := appkit.ModuleFunc("web", func(*appkit.Registry) error { return nil })
	app := newHTTPApp([]appkit.Module{mod}, appkit.Security(appkit.SecurityMixed), appkit.SkipMigrations())
	if err := app.BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := app.Handler()

	// 1. POST typed scalar + custom json key + raw metadata + allow_empty note
	req := httptest.NewRequest(http.MethodPost, "/v1/connections/c1/sync", strings.NewReader(`+"`{\"limit\":0}`"+`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 422 {
		t.Fatalf("expected 422 for limit=0 (< min=1), got %d %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/connections/c1/sync", strings.NewReader(`+"`{\"limit\":7,\"dryRun\":true,\"meta\":{\"nested\":[1,2]}}`"+`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("sync failed: %d %s", w.Code, w.Body.String())
	}
	if err := web.CheckHTTPResponse("Orders", "POST /v1/connections/{connectionId}/sync", w.Result()); err != nil {
		t.Fatalf("sync CheckHTTPResponse: %v", err)
	}

	// 2. GET top-level typed array
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/orders", nil))
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), "[") {
		t.Fatalf("list failed: %d %s", w.Code, w.Body.String())
	}
	if err := web.CheckHTTPResponse("Orders", "GET /v1/orders", w.Result()); err != nil {
		t.Fatalf("list CheckHTTPResponse: %v", err)
	}

	// 3. Same-status union: array when include_totals omitted, page when true
	for _, url := range []string{"/v1/orders/search", "/v1/orders/search?include_totals=true"} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		if w.Code != 200 {
			t.Fatalf("%s failed: %d %s", url, w.Code, w.Body.String())
		}
		if err := web.CheckHTTPResponse("Orders", "GET /v1/orders/search", w.Result()); err != nil {
			t.Fatalf("%s CheckHTTPResponse: %v", url, err)
		}
	}

	// 4. Explicit native boundaries: binary, redirect, passthrough
	for _, tc := range []struct{ method, url, pattern string }{
		{http.MethodGet, "/v1/orders/export", "GET /v1/orders/export"},
		{http.MethodGet, "/v1/auth/callback", "GET /v1/auth/callback"},
		{http.MethodPost, "/v1/partner/webhook", "POST /v1/partner/webhook"},
	} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.url, nil))
		if err := web.CheckHTTPResponse("Orders", tc.pattern, w.Result()); err != nil {
			t.Fatalf("%s CheckHTTPResponse: %v", tc.pattern, err)
		}
	}
}
`))
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), dir, check); err != nil {
			t.Fatalf("Generate(check=%t): %v", check, err)
		}
	}
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-mod=readonly", "-v", "./cmd/shop", "./internal/web")
}

func TestV261PublishedContractAppkitInDomain(t *testing.T) {
	d := packageProject(t)
	const contractAppkit = `syntax = "v2"

contract fixturev2
system catalog
version 2

type Item struct {
    ID   string ` + "`json:\"id\"`" + `
    Name string ` + "`json:\"name\"`" + `
}

type PingRequest struct {
    ItemID string ` + "`json:\"item_id\" validate:\"required\"`" + `
}

type PingResponse struct {
    Item Item ` + "`json:\"item\"`" + `
}

type Service interface {
    @doc "Ping catalog item."
    @rpc("/v2/catalog/ping")
    @idempotent
    Ping(PingRequest) (PingResponse, error)
}
`
	write(t, d, "contract/fixturev2/contract.appkit", []byte(contractAppkit))
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), d, check); err != nil {
			t.Fatalf("Generate(check=%t) with contract.appkit failed: %v", check, err)
		}
	}
	for _, name := range []string{"service_v2.gen.go", "client_v2.gen.go", "server_v2.gen.go", "openapi_v2.yaml"} {
		if _, err := os.Stat(filepath.Join(d, "contract/fixturev2", name)); err != nil {
			t.Fatalf("missing generated file %s: %v", name, err)
		}
	}
	// Reject having both contract.yaml and contract.appkit in the same package.
	write(t, d, "contract/fixturev2/contract.yaml", []byte(published))
	if err := Generate(t.Context(), d, true); err == nil {
		t.Fatal("expected conflict error when both contract.appkit and contract.yaml exist")
	}
}
