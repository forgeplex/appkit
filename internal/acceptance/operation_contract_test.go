package acceptance

import (
	"bytes"
	yaml "go.yaml.in/yaml/v3"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
)

func TestOperationContract(t *testing.T) {
	p := &manifest.Project{Kind: "domain", Domain: "catalog", Module: "example.test/catalog", Postgres: true}
	query := strings.Replace(readItem, "    action: read", "    validate: |\n      func(in Input) bool { return in.ID != \"denied\" }\n    rules: {id: {max_length: 8}, title: {enum: [item]}}\n    action: read", 1)
	query = strings.NewReplacer("output: [id, title]", "output: [id, title, review, info]", "title: {enum: [item]}", "title: {enum: [item]}, review: {optional: true, enum: [accepted]}, info: {optional: true, fields: {code: {enum: [ok]}}}").Replace(query)
	for _, bad := range []string{"id: {optional: true}", "unknown: {format: uuid}", "id: {format: float}", "id: {format: decimal, precision: 2, scale: 3}", "id: {unknown: x}"} {
		if _, err := assembly.Render(p, []byte(strings.Replace(query, "id: {max_length: 8}", bad, 1))); err == nil {
			t.Fatalf("bad rule accepted: %s", bad)
		}
	}
	command := strings.Replace(createItem, "input: {id:", "rules: {pin: {sensitive: true, distinct_from: id}}\n    input: {pin: body.pin, id:", 1)
	for _, bad := range []string{"pin: {sensitive: true, fields: {secret: {optional: true}}}", "pin: {distinct_from: unknown}", "pin: {distinct_from: pin}", "id: {sensitive: true}", "code: {sensitive: true}", "pin: {sensitive: true, enum: [bad]}"} {
		if _, err := assembly.Render(p, []byte(query+strings.Replace(command, "pin: {sensitive: true, distinct_from: id}", bad, 1))); err == nil {
			t.Fatal(bad)
		}
	}
	command = strings.NewReplacer("rules: {pin:", "rules: {batch: {fields: {lines: {items: {fields: {cost: {format: decimal, precision: 8, scale: 2}}}, min_items: 1, max_items: 3}}}, pin:", "input: {pin:", "input: {batch: body.batch, pin:", "output: [id, title]", "output: [id, title, batch]").Replace(command)
	command = strings.NewReplacer("input: {batch:", "input: {memo: body.private_note, details: body.details, labels: body.labels, tags: body.tags, rows: body.rows, note: body.comment, batch:", "pin: {sensitive:", "memo: {optional: true, sensitive: true, max_length: 16}, labels: {optional: true, string_map_bytes: 4}, details: {optional: true, fields: {label: {}}}, tags: {optional: true, sensitive: true, max_items: 2, items: {}}, rows: {sensitive: true, max_items: 3, items: {fields: {sku: {}, label: {optional: true, enum: [gift]}}}}, note: {optional: true, enum: [rush]}, pin: {sensitive:").Replace(command)
	source := query + command + `  - name: ListReviews
    resource: catalog/v1/reviews
    action: list
    permission: catalog:read
    input: {filter: query.state}
    output: [id, outcome, detail]
    rules: {filter: {optional: true, enum: [accepted]}, detail: {optional: true, fields: {code: {enum: [ok]}}}, outcome: {optional: true, enum: [accepted]}}
  - name: ReportReviews
    resource: catalog/v1/reviews
    action: report
    summary: {accepted: {format: integer, min: "0"}}
    permission: catalog:read
    input: {}
    output: [id, outcome, detail]
    rules: {detail: {optional: true, fields: {code: {enum: [ok]}}}, outcome: {optional: true, enum: [accepted]}}
errors:
  - {code: ITEM_MISSING, status: 404, message: missing}
events:
  - name: ItemAdded
    topic: catalog.item.added
    fields: [{name: title, type: string}]
`
	if _, err := assembly.Render(p, []byte(source)); err != nil {
		t.Fatal(err)
	}
	w := newWorkspace(t)
	input := filepath.Join(w.contracts, "contract.yaml")
	out := filepath.Join(w.contracts, "api")
	write(t, input, []byte(source))
	if err := gen.Contract(input, out); err != nil {
		t.Fatal(err)
	}
	if err := gen.CheckContract(input, out); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"service.gen.go": "type Service interface", "client.gen.go": "/rpc/catalog/GetItem",
		"server.gen.go": "/rpc/catalog/CreateItem", "openapi.yaml": "/rpc/catalog/CreateItem",
		"contract_events.gen.go": "ItemAdded", "contract_errors.gen.go": "ErrItemMissing",
	} {
		if !bytes.Contains(read(t, filepath.Join(out, file)), []byte(want)) {
			t.Errorf("%s missing %s", file, want)
		}
	}
	for _, want := range []string{"x-appkit-validation: server-authoritative", "type: array", "maxItems: 3", "x-appkit-scale: 2", "maxLength: 8", "writeOnly: true", "x-appkit-distinct-from:", "additionalProperties: false", "enum:"} {
		if !bytes.Contains(read(t, filepath.Join(out, "openapi.yaml")), []byte(want)) {
			t.Fatal(want)
		}
	}
	var spec map[string]any
	if err := yaml.Unmarshal(read(t, filepath.Join(out, "openapi.yaml")), &spec); err != nil {
		t.Fatal(err)
	}
	create := spec["components"].(map[string]any)["schemas"].(map[string]any)["CreateItemRequest"].(map[string]any)
	if slices.Contains(create["required"].([]any), any("note")) || create["properties"].(map[string]any)["note"] == nil {
		t.Fatal(create)
	}
	memo := create["properties"].(map[string]any)["memo"].(map[string]any)
	if slices.Contains(create["required"].([]any), any("memo")) || memo["writeOnly"] != true {
		t.Fatal(memo)
	}
	labels := create["properties"].(map[string]any)["labels"].(map[string]any)
	if slices.Contains(create["required"].([]any), any("labels")) || labels["type"] != "object" || labels["additionalProperties"].(map[string]any)["type"] != "string" || labels["x-appkit-string-map-bytes"] != 4 {
		t.Fatal(labels)
	}
	rows := create["properties"].(map[string]any)["rows"].(map[string]any)
	if rows["writeOnly"] != true || !slices.Contains(create["required"].([]any), any("rows")) {
		t.Fatal(rows)
	}
	rowShape := rows["items"].(map[string]any)
	if !slices.Equal(rowShape["required"].([]any), []any{"sku"}) || rowShape["properties"].(map[string]any)["label"] == nil {
		t.Fatal(rowShape)
	}
	request := spec["components"].(map[string]any)["schemas"].(map[string]any)["ListReviewsRequest"].(map[string]any)
	if slices.Contains(request["required"].([]any), any("filter")) || request["properties"].(map[string]any)["filter"] == nil {
		t.Fatal(request)
	}
	reply := spec["components"].(map[string]any)["schemas"].(map[string]any)["GetItemReply"].(map[string]any)
	if !slices.Equal(reply["required"].([]any), []any{"id", "title"}) || reply["properties"].(map[string]any)["review"] == nil {
		t.Fatal(reply)
	}
	for _, name := range []string{"ListReviewsReply", "ReportReviewsReply"} {
		page := spec["components"].(map[string]any)["schemas"].(map[string]any)[name].(map[string]any)
		_, hasSummary := page["properties"].(map[string]any)["summary"]
		if hasSummary != (name == "ReportReviewsReply") || slices.Contains(page["required"].([]any), any("summary")) != hasSummary {
			t.Fatal(name, page)
		}
		row := page["properties"].(map[string]any)["items"].(map[string]any)["items"].(map[string]any)
		detail := row["properties"].(map[string]any)["detail"].(map[string]any)
		if detail["type"] != "object" || !slices.Equal(detail["required"].([]any), []any{"code"}) {
			t.Fatalf("%s detail schema %v", name, detail)
		}
		if !slices.Contains(page["required"].([]any), any("items")) || !slices.Equal(row["required"].([]any), []any{"id"}) || row["properties"].(map[string]any)["outcome"] == nil {
			t.Fatalf("%s: %v", name, page)
		}
	}
	for _, name := range []string{"CreateItemRequest", "CreateItemReply"} {
		node := spec
		for _, key := range []string{"components", "schemas", name, "properties", "batch", "properties", "lines", "items", "properties", "cost"} {
			child, ok := node[key].(map[string]any)
			if !ok {
				t.Fatalf("%s missing schema node %s", name, key)
			}
			node = child
		}
		if node["x-appkit-scale"] != 2 || node["x-appkit-precision"] != 8 {
			t.Fatalf("%s cost schema: %v", name, node)
		}
	}
	write(t, filepath.Join(out, "binding_test.go"), render(t, "operation_rpc_test.go.tmpl", nil))
	logs := w.goOK(t, w.contracts, nil, "test", "-v", "-count=1", "-mod=mod", "./...")
	for _, binding := range []string{"local", "https"} {
		if !bytes.Contains(logs, []byte("PASS: TestOperationBindings/"+binding+" ")) {
			t.Fatalf("missing %s execution: %s", binding, logs)
		}
	}
	optionalRows := strings.Replace(source, "rows: {sensitive: true,", "rows: {optional: true, sensitive: true,", 1)
	if _, err := assembly.Render(p, []byte(optionalRows)); err != nil {
		t.Fatal(err)
	}
	withTag := strings.Replace(source, "input: {filter: query.state}", "input: {filter: query.state, tag: query.tag}", 1)
	for _, bad := range []string{
		strings.Replace(source, "output: [id, title, batch]", "output: [id, title, batch, details]", 1),
		strings.Replace(source, "fields: {code: {enum: [ok]}}", "string_map_bytes: 50", 1),
		strings.Replace(source, "fields: {code: {enum: [ok]}}", "fields: {child: {optional: true, fields: {code: {}}}}", 1),
		strings.Replace(source, "tags: body.tags", "tags: query.tags", 1),
		strings.Replace(source, "tags: {optional: true, sensitive: true, max_items: 2, items: {}}", "tags: {optional: true, sensitive: true, max_items: 2, items: {fields: {id: {sensitive: true, optional: true}}}}", 1),
		strings.Replace(source, "rows: body.rows", "rows: query.rows", 1),
		strings.Replace(source, "output: [id, title, batch]", "output: [id, title, batch, rows]", 1),
		strings.Replace(optionalRows, "output: [id, title, batch]", "output: [id, title, batch, rows]", 1),
		strings.Replace(source, "outcome: {optional: true, enum: [accepted]}", "outcome: {optional: true, items: {}, max_items: 2}", 1),
		strings.Replace(source, "action: list", "action: list\n    validate: 'func(in Input) bool { return in.Filter != \"bad\" }'", 1),
		strings.Replace(withTag, "rules: {filter:", "rules: {tag: {distinct_from: filter}, filter:", 1),
		strings.Replace(source, "rules: {batch:", "rules: {code: {optional: true}, batch:", 1),
		strings.Replace(source, "cost: {format: decimal", "cost: {optional: true, format: decimal", 1),
		strings.Replace(source, "pin: {sensitive: true, distinct_from: id}", "pin: {optional: true, sensitive: true, distinct_from: id}", 1),
		strings.Replace(source, "memo: body.private_note", "memo: query.memo", 1),
		strings.Replace(source, "output: [id, title, batch]", "output: [id, title, batch, memo]", 1),
		strings.Replace(source, "memo: {optional: true, sensitive: true, max_length: 16}", "memo: {optional: true, sensitive: true, fields: {value: {}}}", 1),
		source + "methods: []\n", strings.Replace(source, "action: read", "action: create", 1), strings.Replace(source, "status: 404", "status: 201", 1)} {
		if _, err := assembly.Render(p, []byte(bad)); err == nil {
			t.Error("accepted invalid application")
		}
		if _, err := gen.RenderContractSource("contract.yaml", []byte(bad)); err == nil {
			t.Error("accepted invalid contract")
		}
	}
}

func TestSensitiveRowCommand(t *testing.T) {
	p := &manifest.Project{Kind: "domain", Domain: "catalog", Module: "example.test/catalog", Postgres: true}
	for _, presence := range []string{"", "optional: true, "} {
		command := strings.Replace(createItem, "input: {id:", "rules: {rows: {"+presence+"sensitive: true, items: {fields: {sku: {}, note: {optional: true}}}, max_items: 3}}\n    input: {rows: body.rows, id:", 1)
		files, err := assembly.Render(p, []byte(readItem+command))
		if err != nil {
			t.Fatal(err)
		}
		op := files["internal/catalog/op_createitem.gen.go"]
		for _, want := range []string{"func (CreateItemInput) String()", "func (CreateItemInput) GoString()", "func (CreateItemInput) LogValue()", "[REDACTED]"} {
			if !bytes.Contains(op, []byte(want)) {
				t.Fatalf("request with sensitive rows alone lacks %q", want)
			}
		}
	}
}
