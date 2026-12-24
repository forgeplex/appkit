package gen

import (
	"strings"
	"testing"
)

func TestLegacySyntaxRejected(t *testing.T) {
	const oldYAML = `version: 1
domain: catalog
types:
  Input:
    id: string
operations:
  Submit: {command: create, input: Input, output: Input, resource: items, permission: update}
`
	if _, err := FormatDSL("contract/item.appkit", []byte(oldYAML)); err == nil || !strings.Contains(err.Error(), "docs/DSL.md") {
		t.Fatalf("expected legacy YAML .appkit rejection, got %v", err)
	}
}

func TestNativeDiagnostics(t *testing.T) {
	for _, s := range []string{`type A struct { ID string ID string }`, `type A {x string(optional, optional)}`, `type A struct {} type A struct {}`, `@permission(read) @permission(read) query Get(A) returns (B) on "x" read`, `@middleware(Check) command X(A) returns (B) on "x" create`, `type A {x string(typo=2)}`, `type A { x ` + strings.Repeat("list<", 30) + `string` + strings.Repeat(">", 30) + ` }`, `permission read "oops`} {
		if _, err := FormatDSL("decl.appkit", []byte("syntax=\"v2\"\ndomain shop\n"+s)); err == nil || !strings.Contains(err.Error(), "decl.appkit:3:") {
			t.Fatal(s, err)
		}
	}
	const adapterSrc = `syntax = "v2"
@server (adapter: "internal/web")
service Web {
    @public
    @handler Ping
    get /ping
}
`
	for _, name := range []string{"", "typo", "First, First", "First,", "First) @middleware(Second"} {
		s := strings.Replace(adapterSrc, "@public", "@middleware("+name+")\n    @public", 1)
		if _, err := ParseHTTP("http/web.appkit", []byte(s)); err == nil {
			t.Fatal(name)
		}
	}
}
