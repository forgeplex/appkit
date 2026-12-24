package gen

import (
	"bytes"
	"strings"
	"testing"
)

const responseExample = `syntax = "v2"
type View struct { ID string }
type Failure struct { Reason string }
@server(adapter:"internal/site") service Jobs {
 @public @handler Show get /item returns (View)
 @public @handler Start post /jobs returns {
    409 (json Failure)
    202 (json View) headers ("Location": string "Cache-Control": "no-store")
    200 (json View) headers ("Cache-Control": "no-store")
    204 (empty)
 }
 @authenticated @handler Sink post /sink returns (native View, ...)
 @public @handler Events get /events returns (sse)
 @public @handler Socket get /socket returns (websocket)
 @public @handler History get /history returns (native []View, ...)
}
`

func TestHTTPResponses(t *testing.T) {
	first, err := FormatDSL("http/site.appkit", []byte(responseExample))
	if err != nil {
		t.Fatal(err)
	}
	second, err := FormatDSL("http/site.appkit", first)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal(err, string(first), string(second))
	}
	set, err := ParseHTTP("http/site.appkit", first)
	if err != nil {
		t.Fatal(err)
	}
	r := set.Routes
	if r[5].Typed() || r[5].Access.OutputType() != "[]View" || !bytes.Contains(first, []byte("returns (native []View, ...)")) {
		t.Fatal("lost native array type", string(first))
	}
	branches := r[1].Access.Responses
	if !r[0].Typed() || r[0].resultType() != "View" || r[0].Access.Responses[0].Kind != "data" || r[0].Access.Responses[0].Status != 200 || r[1].resultType() != "JobsStartResponse" || len(branches) != 4 || branches[1].Status != 202 || branches[1].Type != "View" || branches[1].Headers["Cache-Control"] != "no-store" || len(branches[3].Fields) != 1 || r[2].Typed() || !r[2].Access.Responses[0].Open || r[3].Access.Responses[0].Status != 200 || r[4].Access.Responses[0].Status != 101 {
		t.Fatalf("%+v", r)
	}
	set.Package, set.Constructor = "site", &HandlerConstructor{}
	gen, err := RenderAdapterGo(set)
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := RenderAdapterGo(set)
	if err != nil || !bytes.Equal(gen, repeat) {
		t.Fatal("unstable generation", err)
	}
	for _, fragment := range []string{"h.Show(req.Context())", "h.Start(req.Context())", "http.HandlerFunc(h.Sink)", "http.HandlerFunc(h.Events)", "http.HandlerFunc(h.Socket)", "http.HandlerFunc(h.History)", "Array: true", "type JobsStartResponse struct", "Status202 *View", "Status409 *Failure", "Status204 bool"} {
		if !strings.Contains(string(gen), fragment) {
			t.Errorf("missing %s in %s", fragment, gen)
		}
	}
}

func TestInvalidHTTPResponses(t *testing.T) {
	const base = `syntax="v2"
type View struct { ID string }
type Secret struct { Token string ` + "\x60" + `sensitive:"true"` + "\x60" + ` }
@server(adapter:"internal/site") service Jobs { @public @handler Start `
	for _, route := range []string{
		"get /x returns { }", "get /x returns { 000 (View) }", "get /x returns { 100 (View) }", "get /x returns { 600 (View) }",
		"get /x returns { 200 (View) 200 (json View) }", "get /x returns { 200 (View) 400 (native View) }",
		"get /x returns { 204 (View) }", "get /x returns { 304 (native View) }", "get /x returns (native Secret)",
		"get /x returns (native [])", "get /x returns (native []Unknown)", "get /x returns (native [][]View)",
		"get /x returns (native []Secret)", "get /x returns { 204 (native []View) }",
		"post /x returns (websocket)", "delete /x returns (sse)", "get /x returns { 200 (websocket) }",
		"get /x returns { 101 (sse) }", "get /x returns (native Unknown)", "head /x returns (native View)",
		`get /x returns (View) headers ()`, `get /x returns (View) headers ("Location": "")`,
		`get /x returns (View) headers ("Location": string "LOCATION": string)`,
		`get /x returns (View) headers ("X-Actor-Id": string)`, `get /x returns (View) headers ("Content-Type": string)`,
		`get /x returns (View) headers ("X-Test": "hello\r\nCookie: bad")`,
	} {
		if _, err := ParseHTTP("http/site.appkit", []byte(base+route+"}")); err == nil || !strings.Contains(err.Error(), "http/site.appkit:") {
			t.Errorf("accepted %s or lost source: %v", route, err)
		}
	}
}
