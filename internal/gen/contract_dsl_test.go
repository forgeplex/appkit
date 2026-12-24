package gen

import (
	"bytes"
	"testing"
)

func TestContractDSLMatchesYAMLByteForByteV1(t *testing.T) {
	const yamlSrc = `version: 1
package: directoryv1
system: account
types:
  - name: Merchant
    doc: 商户摘要
    fields:
      - {name: merchant_id, type: string, required: true}
      - {name: active, type: bool}
      - {name: priority, type: int64}
methods:
  - name: Lookup
    path: /v1/directory/lookup
    internalRPC: tenant
    doc: 查询商户
    idempotent: true
    request:
      - {name: subject, type: string, required: true}
    response:
      - {name: merchants, type: "[]Merchant"}
`
	const dslSrc = `syntax = "v2"

contract directoryv1
system account

// 商户摘要
type Merchant struct {
    MerchantID string ` + "`json:\"merchant_id\" validate:\"required\"`" + `
    Active     bool   ` + "`json:\"active\"`" + `
    Priority   int64  ` + "`json:\"priority\"`" + `
}

type LookupRequest struct {
    Subject string ` + "`json:\"subject\" validate:\"required\"`" + `
}

type LookupResponse struct {
    Merchants []Merchant ` + "`json:\"merchants\"`" + `
}

type Service interface {
    @doc "查询商户"
    @rpc("/v1/directory/lookup")
    @internalRPC(tenant)
    @idempotent
    Lookup(LookupRequest) (LookupResponse, error)
}
`
	want, err := RenderContractSource("contract.yaml", []byte(yamlSrc))
	if err != nil {
		t.Fatalf("yaml render failed: %v", err)
	}
	got, err := RenderContractSource("contract.appkit", []byte(dslSrc))
	if err != nil {
		t.Fatalf("appkit render failed: %v", err)
	}
	if len(want) != len(got) {
		t.Fatalf("file count mismatch: want %d, got %d", len(want), len(got))
	}
	for name, wantBytes := range want {
		gotBytes, ok := got[name]
		if !ok {
			t.Fatalf("missing generated file %s", name)
		}
		if !bytes.Equal(wantBytes, gotBytes) {
			t.Fatalf("generated %s differs between contract.yaml and contract.appkit:\n--- YAML ---\n%s\n--- APPKIT ---\n%s", name, wantBytes, gotBytes)
		}
	}
	if err := CheckContractCompatibilitySources("contract.yaml", []byte(yamlSrc), "contract.appkit", []byte(dslSrc)); err != nil {
		t.Fatalf("yaml -> appkit compatibility check failed: %v", err)
	}
	dirs, err := CompareContractDirections([]byte(yamlSrc), []byte(dslSrc))
	if err != nil {
		t.Fatalf("CompareContractDirections failed: %v", err)
	}
	for _, d := range dirs.Directions {
		if len(d.Issues) != 0 {
			t.Fatalf("unexpected direction issues %s->%s: %+v", d.Client, d.Server, d.Issues)
		}
	}
	formatted, err := FormatDSL("contract/directoryv1/contract.appkit", []byte(dslSrc))
	if err != nil {
		t.Fatalf("FormatDSL failed on contract.appkit: %v", err)
	}
	if !bytes.Equal(formatted, []byte(dslSrc)) {
		t.Fatalf("FormatDSL altered contract.appkit")
	}
}

func TestContractDSLMatchesYAMLByteForByteV2Streaming(t *testing.T) {
	const yamlSrc = `version: 2
package: directoryv2
system: account
types:
  - name: Merchant
    fields:
      - {name: merchant_id, type: string}
      - {name: name, type: string}
methods:
  - name: CheckMembership
    path: /v2/directory/check
    doc: Recheck membership.
    kind: unary
    idempotent: true
    request:
      - {name: subject, type: string, required: true}
    response:
      - {name: allowed, type: bool}
      - {name: permissions, type: "[]string"}
  - name: StreamUpdates
    path: /v2/directory/updates
    doc: Stream directory updates.
    kind: server_stream
    cursor_field: cursor
    terminal_event: directory.done
    request:
      - {name: since, type: string}
    response:
      - {name: cursor, type: string}
      - {name: merchant, type: Merchant}
`
	const dslSrc = `syntax = "v2"

contract directoryv2
system account
version 2

type Merchant struct {
    MerchantID string ` + "`json:\"merchant_id\"`" + `
    Name       string ` + "`json:\"name\"`" + `
}

type CheckMembershipRequest struct {
    Subject string ` + "`json:\"subject\" validate:\"required\"`" + `
}

type CheckMembershipResponse struct {
    Allowed     bool     ` + "`json:\"allowed\"`" + `
    Permissions []string ` + "`json:\"permissions\"`" + `
}

type StreamUpdatesRequest struct {
    Since string ` + "`json:\"since\"`" + `
}

type StreamUpdatesResponse struct {
    Cursor   string   ` + "`json:\"cursor\"`" + `
    Merchant Merchant ` + "`json:\"merchant\"`" + `
}

type Service interface {
    @doc "Recheck membership."
    @rpc("/v2/directory/check")
    @idempotent
    CheckMembership(CheckMembershipRequest) (CheckMembershipResponse, error)

    @doc "Stream directory updates."
    @rpc(server_stream, "/v2/directory/updates")
    @cursor("cursor")
    @terminalEvent("directory.done")
    StreamUpdates(StreamUpdatesRequest) (StreamUpdatesResponse, error)
}
`
	want, err := RenderContractSource("contract.yaml", []byte(yamlSrc))
	if err != nil {
		t.Fatalf("yaml v2 render failed: %v", err)
	}
	got, err := RenderContractSource("contract.appkit", []byte(dslSrc))
	if err != nil {
		t.Fatalf("appkit v2 render failed: %v", err)
	}
	for name, wantBytes := range want {
		if !bytes.Equal(wantBytes, got[name]) {
			t.Fatalf("v2 generated %s differs:\n--- YAML ---\n%s\n--- APPKIT ---\n%s", name, wantBytes, got[name])
		}
	}
}
