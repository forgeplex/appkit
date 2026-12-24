package assembly

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWrapperPatterns(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "routes.go", []byte(`package routes
 func bind(){
   //line spoof.go:101
   (add)("POST /private",permission,callbackName)
   mountZone("PUT /private/"+id+"-state",permission,callbackName)
   mount(reg, "GET", root+"/sensitive", perm, fn)
   register[Input]( "DELETE", path, callbackName)
   guard.MountProtected("/sensitive",mode,fn)
   reg.MountPublic("GET /private",callbackName)
   fmt.Printf("POST /private")
   http.NewRequest("GET","/sensitive",nil)
   client.Do(ctx, "PUT", "/sensitive",data)
   fn("custom /private",callbackName)
   add("GET "+path,callbackName)
 }
 `))
	got, err := mountCandidates(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 {
		t.Fatalf("%+v", got)
	}
	for i, want := range []string{"POST", "PUT", "GET", "DELETE", "", "GET"} {
		if got[i].Line != 4+i || got[i].Method != want || (i < 5 && got[i].Call != "wrapper") || (i == 5 && got[i].Call != "MountPublic") {
			t.Fatalf("%d: %+v", i, got[i])
		}
	}
	if next := got[5].Next; !strings.Contains(next, "@handler") || !strings.Contains(next, "@middleware") || !strings.Contains(next, "appkit gen app") {
		t.Fatal("missing registration guidance", next)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"private", "sensitive", "Protected", "Zone", "spoof", "permission", "callbackName"} {
		if strings.Contains(string(b), s) {
			t.Fatal("report contains argument, identifier or directive", s)
		}
	}
}

func TestWrapperOnlyFile(t *testing.T) {
	dir := t.TempDir()
	const path = "bindings.go"
	body := []byte(`package routes
func bind() {
//line not-real.go:111
    bindLocal("GET /item", h)
}`)
	write(t, dir, path, body)
	got, err := mountCandidates(dir, map[string][]byte{path: body})
	if err != nil || len(got) > 0 {
		t.Fatalf("generated %v %v", got, err)
	}
	got, err = mountCandidates(dir, nil)
	if err != nil || len(got) != 1 || got[0] != (MountCandidate{File: path, Line: 4, Column: 5, Call: "wrapper", Method: "GET", Next: "核对调用方和监听面。独立服务需单独验证，受管入口请在 DSL 声明"}) {
		t.Fatalf("local %v %v", got, err)
	}
	write(t, dir, "z.go", []byte("package routes\nfunc broken(){ bindLocal("))
	got, err = mountCandidates(dir, nil)
	if err == nil || len(got) != 0 {
		t.Fatalf("partial inventory %v %v", got, err)
	}
}

func TestMountMethodConstants(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "routes.go", []byte(`package routes
import web "net/http"
import fake "example.org/other"
func bind() {
    mount(web.MethodGet, "/private", h)
    registerLocal(reg, (web.MethodDelete), url, h)
    mux.HandleFunc(web.MethodPatch+" /private/"+id, h)
    reg.MountPublic("POST "+prefix+"/private", h)
    mountLocal(web.MethodHead+" "+prefix, h)
    mount(fake.MethodGet, "/private", h)
    mount(web.MethodUnknown, "/private", h)
    mount(web.MethodGet, "/private")
    web.NewRequest(web.MethodGet, "/private", nil)
    client.Do(ctx, web.MethodGet, "/private", nil)
    add(web.MethodGet+path, h)
}`))
	write(t, dir, "second.go", []byte(`package routes
import "net/http"
func bindMore() {
    mount(web.MethodGet, "/private", h)
    mount(http.MethodOptions, "/private", h)
    reg.MountUserProtocol("Content","PUT /files/{id}","files:upload",h)
}`))
	got, err := mountCandidates(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"GET", "DELETE", "PATCH", "POST", "HEAD", "OPTIONS", "PUT"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, m := range want {
		if got[i].Method != m || (i < 5 && got[i].Line != 5+i) || (i == 5 && got[i].Line != 5) {
			t.Fatalf("%d: %+v", i, got[i])
		}
	}
}
