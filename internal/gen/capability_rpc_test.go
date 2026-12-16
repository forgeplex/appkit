package gen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const capabilityMethod = `version: 2
package: fixture
system: fixture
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

func TestCapabilityRPCGenerated(t *testing.T) {
	files, err := RenderContractSource("contract.yaml", []byte(capabilityMethod))
	if err != nil {
		t.Fatal(err)
	}
	schema := string(files["openapi_v2.yaml"])
	for _, part := range []string{"x-appkit-max-request-bytes: 1048576", "fixture.RenderRequestV2", "fixture.RenderResponseV2"} {
		if !strings.Contains(schema, part) {
			t.Errorf("missing %s", part)
		}
	}
	dir := newTransportFixture(t)
	files["types.go"] = []byte("package fixture\ntype RenderRequestV2 struct{ Parts []struct{Data string} }\ntype RenderResponseV2 struct{ Count int }")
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
 "net/http/httptest"
 "sync/atomic"
 "strings"
 "testing"
)

type provider struct{ n atomic.Int32 }
func(p *provider) Render(ctx context.Context,req RenderRequestV2)(RenderResponseV2,error){
 p.n.Add(1)
 return RenderResponseV2{Count:len(req.Parts)},nil
}
func TestGenerated(t *testing.T){
 p:=new(provider)
 h:=NewHTTPHandlerV2(WrapServiceV2(p,TimeoutsV2{}))
 for _,bad:=range []string{"{}", "{\"Parts\":[{\"Data\":null}]}", "{\"Parts\":[{\"data\":\"a\"}]}","{\"Parts\":[],\"Parts\":[]}","{\"Parts\":[]}", "{\"Parts\":[{\"Data\":\""+strings.Repeat("x",1<<20)+"\"}]}"}{
 r:=httptest.NewRequest("POST","/v2/render",strings.NewReader(bad))
 if bad!="{}"{r.Header.Set("Content-Type","application/json")}
 if bad=="{\"Parts\":[]}"{r.URL.RawQuery="other=true"}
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
 req.Parts=append(req.Parts,struct{Data string}{"hello"})
 got,err:=client.Render(t.Context(),req)
 if err!=nil || got.Count!=1 || p.n.Load()!=1{t.Fatalf("got %v, %v, calls=%d",got,err,p.n.Load())}
}
`
