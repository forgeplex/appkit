package gen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const capabilityMethod = `version: 2
package: fixture
system: fixture
types:
  - name: RenderRequest
    fields: [{name: parts, type: "[]Part"}]
  - name: Part
    fields:
      - {name: data, type: string}
      - {name: labels, type: "map[string]number", omit: empty}
      - {name: at, type: "*timestamp", omit: empty}
  - name: Result
    fields: [{name: count, type: int}]
  - {name: RenderResponse, alias: Result}
methods:
  - name: Render
    path: /v2/render
    doc: Render a preview
    kind: unary
    internalRPC: service
    invokeMiB: 1
`

func TestCapabilityRPCDeclaration(t *testing.T) {
	for _, pair := range [][2]string{
		{"name: RenderRequest", "name: Other"}, {"name: RenderResponse", "name: Other"},
		{"alias: Result", "alias: Missing"}, {"alias: Result", "alias: RenderResponse"},
		{"[]Part", "[]Missing"}, {"[]Part", "[]RenderRequest"}, {"[]Part", "[]float64"},
		{"omit: empty", "omit: typo"}, {"type: string", "type: string, required: true"},
		{"name: data", "name: labels"}, {"name: labels", "name: data_"},
		{"type: string", "type: any"}, {"type: string", "type: string, typo: true"},
		{"invokeMiB: 1", "invokeMiB: 0"}, {"invokeMiB: 1", "invokeMiB: 65"}, {"invokeMiB: 1", "invokeMiB: null"},
		{"internalRPC: service", ""}, {"internalRPC: service", "internalRPC: tenant"}, {"kind: unary", "kind: server_stream"},
		{"invokeMiB: 1", "invokeMiB: 1\n    request: []"}, {"invokeMiB: 1", "invokeMiB: 1\n    response: [{name: a, type: string}]"},
		{"invokeMiB: 1", "invokeMiB: 1\n    idempotent: true"},
	} {
		if _, err := RenderContractSource("contract.yaml", []byte(strings.Replace(capabilityMethod, pair[0], pair[1], 1))); err == nil {
			t.Errorf("accepted %q", pair)
		}
	}
}

func TestInvocationSchemaScope(t *testing.T) {
	const other = `
  - name: List
    path: /v2/list
    doc: List previews
    kind: unary
    internalRPC: service
    response: [{name: items, type: "[]Part"}]
`
	simple := strings.Replace(capabilityMethod, "type: int}", "type: int64}", 1) + strings.Replace(other, "[]Part", "[]Result", 1)
	if _, err := RenderContractSource("contract.yaml", []byte(simple)); err != nil {
		t.Fatal(err)
	}
	for _, decl := range []string{capabilityMethod + other, capabilityMethod + strings.Replace(other, "[]Part", "[]RenderRequest", 1), strings.Replace(capabilityMethod, "name: Part", "name: Part\n    alias: Result", 1)} {
		if _, err := RenderContractSource("contract.yaml", []byte(decl)); err == nil {
			t.Fatal("accepted invalid shared DTO or alias")
		}
	}
	for _, depth := range []int{30, 31} {
		var nested strings.Builder
		for i := 1; i < depth; i++ {
			typ := fmt.Sprintf("Node%d", i+1)
			if i == depth-1 {
				typ = "string"
			}
			fmt.Fprintf(&nested, "  - name: Node%d\n    fields: [{name: value, type: \"[]%s\"}]\n", i, typ)
		}
		start := strings.Index(capabilityMethod, "  - name: Part")
		end := strings.Index(capabilityMethod, "  - name: Result")
		decl := strings.Replace(capabilityMethod[:start], "[]Part", "[]Node1", 1) + nested.String() + capabilityMethod[end:]
		if _, err := RenderContractSource("contract.yaml", []byte(decl)); (err == nil) != (depth == 30) {
			t.Fatalf("depth %d: %v", depth, err)
		}
	}
}

func TestCapabilityRPCGenerated(t *testing.T) {
	files, err := RenderContractSource("contract.yaml", []byte(capabilityMethod))
	if err != nil {
		t.Fatal(err)
	}
	schema := string(files["openapi_v2.yaml"])
	for _, part := range []string{"x-appkit-max-request-bytes: 1048576", "RenderRequestV2:", "RenderResponseV2:", "#/components/schemas/PartV2", "#/components/schemas/ResultV2", "additionalProperties:", "type: number", "format: date-time"} {
		if !strings.Contains(schema, part) {
			t.Errorf("missing %s", part)
		}
	}
	dir := newTransportFixture(t)
	files["roundtrip_test.go"] = []byte(capabilityRoundTrip)
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	runTransportFixture(t, dir)
}

const capabilityRoundTrip = `package fixture

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "sync/atomic"
 "strings"
 "testing"
)

type provider struct{ n atomic.Int32 }
func(p *provider) Render(ctx context.Context,req RenderRequestV2)(RenderResponseV2,error){
 if len(req.Parts)!=1 || req.Parts[0].Labels["score"]!="1.234567890123456789"{panic("number changed")}
 p.n.Add(1)
 return RenderResponseV2{Count:len(req.Parts)},nil
}
func TestGenerated(t *testing.T){
 p:=new(provider)
 h:=NewHTTPHandlerV2(WrapServiceV2(p,TimeoutsV2{}))
 for _,bad:=range []string{"{}", "{\"parts\":[{\"labels\":{\"score\":\"1.5\"}}]}", "{\"parts\":[{\"data\":null}]}", "{\"parts\":[{\"Data\":\"a\"}]}","{\"parts\":[],\"parts\":[]}","{\"parts\":[]}", "{\"parts\":[{\"data\":\""+strings.Repeat("x",1<<20)+"\"}]}"}{
 r:=httptest.NewRequest("POST","/v2/render",strings.NewReader(bad))
 if bad!="{}"{r.Header.Set("Content-Type","application/json")}
 if bad=="{\"parts\":[]}"{r.URL.RawQuery="other=true"}
 r.ContentLength=-1
 w:=httptest.NewRecorder()
 h.ServeHTTP(w,r)
 want:=422
 if len(bad)>1<<20{want=413}
 if w.Code!=want || p.n.Load()!=0 {t.Fatalf("size %d returned %d calls=%d",len(bad),w.Code,p.n.Load())}
 }
 server:=httptest.NewServer(h)
 defer server.Close()
 client:=&ClientV2{base:server.URL,hc:server.Client()}
 var req RenderRequestV2
 req.Parts=append(req.Parts,PartV2{Data:"hello",Labels:map[string]json.Number{"score":"1.234567890123456789"}})
 got,err:=client.Render(t.Context(),req)
 if err!=nil || got.Count!=1 || p.n.Load()!=1{t.Fatalf("got %v, %v, calls=%d",got,err,p.n.Load())}
}
`
