package gen

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func TestServiceRoundTrip(t *testing.T) {
	const spec = `version: 1
# Preserve the request alias and the bounded proof.
operations:
- name: HandshakeKey
  resource: account/v1/keys
  action: handshake
  permission: account:authenticate
  input: {label: body.label}
  output: [challenge_id, challenge]
  rules:
    label: {max_length: 80}
    challenge_id: &bound {max_length: 128}
    challenge: *bound
- name: Lookup
  resource: account/v1/keys
  action: read
  permission: account:read
  input: {id: path.id, filter: query.code}
  output: [title]
  rules: {title: {}}
protocols:
- name: Export
  routes:
    - {pattern: "GET /account/export/summary", permission: "account:export"}
`
	p := &manifest.Project{Kind: "domain", Domain: "account", Module: "example.org/account", Tenant: true, Postgres: true}
	data, err := MigrateDomainSource(p, []byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	path := "contract/account.appkit"
	parsed, err := ParseDomain(p, map[string][]byte{path: data})
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.LocalService || len(parsed.Operations) != 2 || len(parsed.Protocols) != 1 || parsed.Operations[0].Rules["challenge"].MaxLength != 128 || parsed.Operations[1].Input["filter"] != "query.code" || !bytes.Contains(data, []byte("// Preserve")) {
		t.Fatal(string(data))
	}
	formatted, err := FormatDSL(path, data)
	if err != nil || !bytes.Equal(data, formatted) {
		t.Fatal(err, string(data))
	}
	for _, edit := range [][2]string{
		{"service account", "service foreign"}, {"@handler Lookup", "@handler Missing"}, {"@handler Lookup", "@handler HandshakeKey"},
		{"@permission(read)", "@public @permission(read)"}, {"@permission(read)", ""}, {"@permission(read)", "@permission(read) @platform @platform"},
		{"@query", "@command(read)"}, {"get /account/v1/keys/{id}", "post /account/v1/keys/{id}"},
		{"filter = query.code", ""}, {"filter = query.code", "unknown = query.code"}, {"filter = query.code", "filter = principal.id"},
		{"@permission(\"account:export\")", "@unknown"}, {"@command(handshake)", "@tenantLookup(\"account:other\") @command(handshake)"},
	} {
		bad := strings.Replace(string(data), edit[0], edit[1], 1)
		if bad == string(data) {
			t.Fatal("missing fixture", edit)
		}
		if _, err := ParseDomain(p, map[string][]byte{path: []byte(bad)}); err == nil {
			t.Errorf("accepted %q", edit)
		}
	}
	if reflect.DeepEqual(parsed.Operations[0].Rules, parsed.Operations[1].Rules) {
		t.Fatal("different restrictions merged")
	}
}
