package gen

import (
	"bytes"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestAdapterTypedScalarsCustomJSONArraysAndUnions(t *testing.T) {
	dsl := `syntax = "v2"

type SyncInput struct {
    ConnectionID string ` + "`json:\"connectionId\"`" + `
    Limit        *int   ` + "`json:\"limit,omitempty\" validate:\"min=1,max=100\"`" + `
    DryRun       *bool  ` + "`json:\"dryRun,omitempty\"`" + `
}

type OrderItem struct {
    OrderID   string          ` + "`json:\"orderId\"`" + `
    SKU       string          ` + "`json:\"SKU\"`" + `
    Processed int             ` + "`json:\"processed\" validate:\"min=0\"`" + `
    Active    bool            ` + "`json:\"active\"`" + `
    Ratio     float64         ` + "`json:\"ratio\" validate:\"min=0,max=1\"`" + `
    Note      string          ` + "`json:\"note\" validate:\"allow_empty\"`" + `
    Approval  *ApprovalInfo   ` + "`json:\"approval,omitempty\" validate:\"nullable\"`" + `
    Metadata  json.RawMessage ` + "`json:\"metadata,omitempty\" validate:\"max_bytes=4096,nullable\"`" + `
}

type ApprovalInfo struct {
    Approver string ` + "`json:\"approver\"`" + `
}

type OrderPage struct {
    Total int         ` + "`json:\"total\"`" + `
    Items []OrderItem ` + "`json:\"items\" validate:\"max_items=100\"`" + `
}

@server (adapter: "internal/orders" prefix: /v1)
service Orders {
    @doc "同步订单并返回计数"
    @permission("orders:write")
    @handler Sync
    post /connections/{connectionId}/sync (SyncInput) returns (json OrderItem) {
        connectionId = path.connectionId
        ...
    }

    @doc "列表返回顶层数组"
    @permission("orders:read")
    @handler List
    get /orders returns (json []OrderItem)

    @doc "支持数组或分页对象的同状态码联合返回"
    @permission("orders:read")
    @handler Search
    get /orders/search returns {
        200 (json []OrderItem | json OrderPage)
        403 (empty)
    }

    @doc "下载导出文件"
    @permission("orders:read")
    @handler Download
    get /orders/export returns {
        200 (binary "text/csv") headers ("Content-Disposition": string)
        206 (binary "text/csv")
    }

    @doc "OAuth 回调重定向"
    @public
    @handler Callback
    get /auth/callback returns {
        303 (redirect)
    }

    @doc "第三方 Webhook 透传"
    @public
    @handler Webhook
    post /webhooks/partner returns (passthrough)
}
`
	// 1. FormatDSL round-trip check
	formatted, err := FormatDSL("http/orders.appkit", []byte(dsl))
	if err != nil {
		t.Fatalf("FormatDSL failed: %v", err)
	}
	if _, err := FormatDSL("http/orders.appkit", formatted); err != nil {
		t.Fatalf("FormatDSL second pass failed: %v", err)
	}

	// 2. ParseHTTP
	set, err := ParseHTTP("http/orders.appkit", formatted)
	if err != nil {
		t.Fatalf("ParseHTTP failed: %v", err)
	}
	set.Package = "orders"
	set.Constructor = &HandlerConstructor{}

	// 3. RenderAdapterGo and verify valid Go syntax
	src, err := RenderAdapterGo(set)
	if err != nil {
		t.Fatalf("RenderAdapterGo failed: %v", err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "appkit_http.gen.go", src, 0); err != nil {
		t.Fatalf("generated Go syntax invalid: %v\n%s", err, src)
	}
	code := string(src)
	for _, want := range []string{
		`"encoding/json"`,
		`OrderID`,
		`values["orderId"] = elem.OrderID`,
		`SKU`,
		`values["SKU"] = elem.SKU`,
		`Processed`,
		`Active`,
		`Ratio`,
		`json.RawMessage`,
		`WriteArray`,
		`Status200OrderItemList`,
		`Status200OrderPage`,
		`Media: "text/csv"`,
		`Kind: "redirect"`,
		`Kind: "passthrough"`,
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("generated adapter Go missing %q:\n%s", want, code)
		}
	}

	// 4. OpenAPI 3.1 export check
	oa, err := (HTTPDocument{Name: "orders", Adapters: []HTTPSet{set}}).Render()
	if err != nil {
		t.Fatalf("OpenAPI Render failed: %v", err)
	}
	oaText := string(oa)
	for _, want := range []string{
		`type: integer`,
		`type: boolean`,
		`type: number`,
		`x-appkit-raw-json: true`,
		`oneOf:`,
		`x-appkit-boundary: binary`,
		`"text/csv":`,
		`x-appkit-boundary: redirect`,
		`x-appkit-boundary: passthrough`,
	} {
		if !bytes.Contains(oa, []byte(want)) {
			t.Fatalf("OpenAPI missing %q:\n%s", want, oaText)
		}
	}
}
