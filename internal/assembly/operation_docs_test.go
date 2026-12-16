package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/contract/wire"
)

func TestOperationDocsDescribeOwnInputsAndDelivery(t *testing.T) {
	var doc strings.Builder
	writeOperation(&doc, operation{Name: "ListReports", Method: "GET", Path: "/reports", Input: map[string]string{"cursor": "query.cursor", "limit": "query.limit", "filter": "query.filter"}, Rules: map[string]wire.Rule{"cursor": {Cursor: true}, "limit": {Default: "20"}, "filter": {Optional: true}}})
	writeOperation(&doc, operation{Name: "ExportReport", Method: "POST", Path: "/reports/actions/export", Confirmation: "reports:export",
		Input:  map[string]string{"command_id": "body.command_id", "labels": "body.labels", "parts": "body.parts", "note": "body.note"},
		Output: []string{"secret"},
		Rules:  map[string]wire.Rule{"labels": {Optional: true, StringMapBytes: 256}, "parts": {Items: &wire.Rule{}}, "note": {Optional: true}, "secret": {Sensitive: true}},
	})
	list, export, ok := strings.Cut(doc.String(), "## ExportReport\n")
	if !ok || strings.Contains(list, "Confirmation") || strings.Contains(list, "Sensitive output") {
		t.Fatalf("misplaced delivery instructions:\n%s", doc.String())
	}
	check := func(section string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(section, want) {
				t.Errorf("missing %q in %s", want, section)
			}
		}
	}
	check(list, "query.filter (optional string)", "query.cursor (optional cursor)", "query.limit (default 20)")
	check(export, "Sensitive output delivered once", "Confirmation reports:export (X-Action-Auth-ID)", "body.command_id (required string)", "body.labels (optional JSON)", "body.parts (required JSON)", "body.note (optional string)")
}

func TestCommandBodyInstructions(t *testing.T) {
	const none = "Send no request body. Even `{}` is invalid."
	const json = "Send a JSON object with Content-Type application/json"
	for _, tc := range []struct {
		op   operation
		want string
	}{
		{operation{Name: "Archive", Kind: "command", Method: "POST", Input: map[string]string{"id": "path.id"}}, none},
		{operation{Name: "Run", Kind: "command", Method: "POST"}, none},
		{operation{Name: "Edit", Kind: "command", Method: "PATCH", Input: map[string]string{"id": "path.id", "note": "body.note"}, Rules: map[string]wire.Rule{"note": {Optional: true}}}, json},
		{operation{Name: "InvokeReport", Action: "invoke", Kind: "command", Method: "POST"}, ""},
		{operation{Name: "GetReport", Kind: "query", Method: "GET"}, ""},
	} {
		var doc strings.Builder
		writeOperation(&doc, tc.op)
		for _, hint := range []string{none, json} {
			if strings.Contains(doc.String(), hint) != (hint == tc.want) {
				t.Errorf("%s: wrong body instructions\n%s", tc.op.Name, doc.String())
			}
		}
	}
}
