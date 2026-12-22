package gen

import (
	"bytes"
	"strings"
	"testing"
)

func TestOneWaySyntax(t *testing.T) {
	const old = `# retained
version: 1
domain: catalog
types:
  Input:
    rows:
      items:
        fields:
          label: {optional: true, enum: [one, two], sensitive: true}
      max_items: 5
events:
  - name: Updated
    topic: catalog.updated
    fields: [{name: id, type: string, required: true}]
  - {name: Removed, topic: catalog.removed, fields: []}
errors:
  - {code: INVALID_ENTRY, status: 400, message: "invalid \"entry\""}
operations:
  Submit: {command: action.submit, input: Input, output: Receipt, resource: items, permission: update, confirmation: submit}

# final note
`
	const path = "contract/item.appkit"
	if _, err := FormatDSL(path, []byte(old)); err == nil || !strings.Contains(err.Error(), "-migrate-syntax") {
		t.Fatal(err)
	}
	got, err := MigrateSyntax(path, []byte(old))
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"// retained", "// final note", "[]struct", `oneof=one two`, "@confirmation(submit)", "action.submit", `event Updated "catalog.updated"`, `400 "invalid \"entry\""`} {
		if !strings.Contains(string(got), fragment) {
			t.Fatal(fragment, string(got))
		}
	}
	for _, fn := range []func(string, []byte) ([]byte, error){FormatDSL, MigrateSyntax} {
		if again, err := fn(path, got); err != nil || !bytes.Equal(again, got) {
			t.Fatal(string(again), err)
		}
	}
	for _, s := range []string{old + "---\nversion: 1\n", old + "extra: true\n", strings.Replace(old, "catalog\n", "null\n", 1), strings.Replace(old, "Input:", "Input: &anchor", 1), strings.Replace(old, "required:", "typo:", 1), strings.Replace(old, "status:", "typo:", 1)} {
		if _, err := MigrateSyntax(path, []byte(s)); err == nil {
			t.Fatal("accepted invalid input", s)
		}
	}
}

func TestNativeDiagnostics(t *testing.T) {
	for _, s := range []string{`type A struct { ID string ID string }`, `type A {x string(optional, optional)}`, `type A struct {} type A struct {}`, `@permission(read) @permission(read) query Get(A) returns (B) on "x" read`, `@middleware(Check) command X(A) returns (B) on "x" create`, `type A {x string(typo=2)}`, `type A { x ` + strings.Repeat("list<", 30) + `string` + strings.Repeat(">", 30) + ` }`, `permission read "oops`} {
		if _, err := FormatDSL("decl.appkit", []byte("syntax=\"v2\"\ndomain shop\n"+s)); err == nil || !strings.Contains(err.Error(), "decl.appkit:3:") {
			t.Fatal(s, err)
		}
	}
	for _, name := range []string{"", "typo", "First, First", "First,", "First) @middleware(Second"} {
		s := strings.Replace(roleFile(t, "http/self"), "@handler", "@middleware("+name+") @handler", 1)
		if _, err := ParseHTTP("http/self.appkit", []byte(s)); err == nil {
			t.Fatal(name)
		}
	}
}
