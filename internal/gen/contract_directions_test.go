package gen

import (
	"os"
	"slices"
	"strings"
	"testing"
)

const directionBase = `version: 1
package: sample
system: probe
types:
  - name: Item
    fields: [{name: value, type: string}]
methods:
  - name: Echo
    path: /echo
    doc: Query items.
    request: [{name: items, type: "[]Item"}]
    response: [{name: result, type: Item}]
`

func TestCompareContractDirections(t *testing.T) {
	replace := func(a, b string) string { return strings.Replace(directionBase, a, b, 1) }
	for _, tc := range []struct {
		name, next           string
		oldClient, newClient []ContractCompatibilityIssue
	}{
		{"identical", directionBase, nil, nil},
		{"new nested optional field", replace("type: string}", "type: string}, {name: extra, type: string}"), nil,
			[]ContractCompatibilityIssue{
				{"methods.Echo.request.items.extra", "unknown_request_field_if_sent"},
				{"methods.Echo.response.result.extra", "response_field_unavailable"},
			}},
		{"stricter nested field", replace("type: string}", "type: string, required: true}"),
			[]ContractCompatibilityIssue{{"methods.Echo.request.items.value", "required_field_not_guaranteed"}},
			[]ContractCompatibilityIssue{{"methods.Echo.response.result.value", "required_field_not_guaranteed"}}},
		{"retry", replace("doc:", "idempotent: true\n    doc:"), nil,
			[]ContractCompatibilityIssue{{"methods.Echo.idempotent", "retry_not_guaranteed"}}},
		{"new method", directionBase + "  - {name: Reset, path: /reset, doc: Clear.}\n", nil,
			[]ContractCompatibilityIssue{{"methods.Reset", "method_not_on_server"}}},
		{"permission", replace("doc:", "internalRPC: tenant\n    permission: probe:view\n    doc:"),
			[]ContractCompatibilityIssue{{"methods.Echo.internalRPC", "internal_rpc_changed"}, {"methods.Echo.permission", "rpc_permission_changed"}},
			[]ContractCompatibilityIssue{{"methods.Echo.internalRPC", "internal_rpc_changed"}, {"methods.Echo.permission", "rpc_permission_changed"}}},
		{"request required", replace("type: \"[]Item\"}", "type: \"[]Item\"}, {name: region, type: string, required: true}"),
			[]ContractCompatibilityIssue{{"methods.Echo.request.region", "required_field_missing"}},
			[]ContractCompatibilityIssue{{"methods.Echo.request.region", "unknown_request_field_if_sent"}}},
		{"type change", replace("type: Item}", "type: string}"),
			[]ContractCompatibilityIssue{{"methods.Echo.response.result", "field_type_changed"}},
			[]ContractCompatibilityIssue{{"methods.Echo.response.result", "field_type_changed"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := CompareContractDirections([]byte(directionBase), []byte(tc.next))
			if err != nil || r.Runtime != "not_verified" || len(r.Directions) != 2 {
				t.Fatalf("report %+v, error %v", r, err)
			}
			for i, want := range [][]ContractCompatibilityIssue{tc.oldClient, tc.newClient} {
				d := r.Directions[i]
				if d.Client != [2]string{"base", "candidate"}[i] || d.Server != [2]string{"candidate", "base"}[i] || len(d.Unverified) != 0 || !slices.Equal(d.Issues, want) {
					t.Fatalf("direction %+v, want issues %+v", d, want)
				}
			}
		})
	}
}

func TestContractDirectionsUnsupported(t *testing.T) {
	for _, src := range []string{
		"version: 1\noperations: []\n",
		"version: 1\npackage: data\ntypes: [{name: Info, fields: [{name: id, type: string}]}]\n",
		directionBase + "mode: inprocess\n",
	} {
		r, err := CompareContractDirections([]byte(src), []byte(src))
		if err != nil || len(r.Directions) != 2 || len(r.Directions[0].Unverified) != 2 || len(r.Directions[1].Unverified) != 2 {
			t.Fatalf("missing unverified scope: %+v, %v", r, err)
		}
	}
	v2, err := os.ReadFile("testdata/contract_v2.yaml")
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(string(v2), "/v2/ping", "/v2/other", 1)
	r, err := CompareContractDirections(v2, []byte(next))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range r.Directions {
		if len(d.Unverified) != 3 || d.Unverified[0].Location != "methods.Chat" || len(d.Issues) != 1 || d.Issues[0].Reason != "path_changed" {
			t.Fatalf("mixed V2 surface: %+v", d)
		}
	}
	r, err = CompareContractDirections(v2, []byte(directionBase))
	if err != nil || len(r.Directions[0].Issues) != 1 || r.Directions[0].Issues[0].Reason != "contract_version_changed" {
		t.Fatalf("version mismatch: %+v %v", r, err)
	}
}

func TestContractDirectionsFirstField(t *testing.T) {
	for _, version := range []string{"1", "2"} {
		t.Run("v"+version, func(t *testing.T) {
			empty := "version: " + version + "\npackage: probe\nsystem: probe\nmethods:\n  - name: Ping\n    path: /ping\n    doc: Ping.\n"
			if version == "2" {
				empty += "    kind: unary\n"
			}
			// Both servers write a JSON object, even when returning only
			// error. Only the client expecting a field may lose data.
			for _, tc := range []struct{ field, reason string }{
				{"type: string", "response_field_unavailable"},
				{"type: string, required: true", "required_field_missing"},
			} {
				next := empty + "    response: [{name: id, " + tc.field + "}]\n"
				before, after := []byte(empty), []byte(next)
				r, err := CompareContractDirections(before, after)
				want := []ContractCompatibilityIssue{{"methods.Ping.response.id", tc.reason}}
				if err != nil || len(r.Directions[0].Issues) != 0 || !slices.Equal(r.Directions[1].Issues, want) {
					t.Fatalf("first response field: %+v, %v", r, err)
				}
				if err := CheckContractCompatibilitySources("base", before, "candidate", after); err == nil {
					t.Fatal("default source check must still reject a changed Go signature")
				}
			}
			// Requests distinguish an absent body from an object.
			r, err := CompareContractDirections([]byte(empty), []byte(empty+"    request: [{name: id, type: string}]\n"))
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range r.Directions {
				if !slices.Contains(d.Issues, ContractCompatibilityIssue{"methods.Ping.request", "body_shape_changed"}) {
					t.Fatalf("missing request body risk: %+v", d)
				}
			}
		})
	}
}
