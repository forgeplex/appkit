package viz

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/assembly"
)

// Compare the same two declarations used by ScanEvents against the decoder
// called by the generated Inbox adapter. V1 Event() uses json.Marshal on the
// typed value, including time.Time, decimal strings and named DTO slices.
func TestEventInboxEncoding(t *testing.T) {
	type Line struct {
		Code string `json:"code"`
	}
	const optionalString = "{optional: true}"
	const lines = "{optional: true, max_items: 5, items: {fields: {code: {}}}}"
	const renamed = "{optional: true, max_items: 5, items: {fields: {sku: {}}}}"
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name, typ, rule, omit string
		value                 any
		accepted              bool
	}{
		{"integer", "int64", optionalString, "", int64(27), false},
		{"boolean", "bool", optionalString, "", true, false},
		{"decimal", "decimal", optionalString, "", "12.30", true},
		{"timestamp", "timestamp", optionalString, "", at, true},
		{"required-timestamp", "timestamp", "{}", "", at, true},
		{"named-list", "[]Line", lines, "", []Line{{Code: "A"}}, true},
		{"optional-named-list", "[]Line", lines, ", omit: empty", []Line{{Code: "A"}}, true},
		{"renamed-list-field", "[]Line", renamed, ", omit: empty", []Line{{Code: "A"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, producer, consumer := eventFixture(t)
			const api = assembly.APIFile
			sent := strings.Replace(eventRead(t, producer, api), "required: true}]",
				fmt.Sprintf("required: true}, {name: detail, type: %q%s}]", tc.typ, tc.omit), 1)
			if tc.typ == "[]Line" {
				sent += "types:\n  - name: Line\n    fields: [{name: code, type: string, required: true}]\n"
			}
			received := strings.Replace(eventRead(t, consumer, api), "input: {id: body.id}",
				"input: {id: body.id, detail: body.data}\n    rules: {detail: "+tc.rule+"}", 1)
			// Keep the typed publication site in the fixture in sync with the
			// non-empty sample serialized below.
			const usecase = "internal/catalog/usecase_createitem.go"
			src := eventRead(t, producer, usecase)
			literal := strings.ReplaceAll(fmt.Sprintf("%#v", tc.value), "viz.Line", "events.Line")
			if tc.typ == "timestamp" {
				src = strings.Replace(src, `"context"`, `"context"; "time"`, 1)
			}
			eventFile(t, producer, usecase, strings.Replace(src, "ID: in.ID}", "ID: in.ID, Detail: "+literal+"}", 1))
			eventFile(t, producer, api, sent)
			eventFile(t, consumer, api, received)
			pinEventFixture(t, host, producer, consumer)
			_, _, ops, _, err := assembly.EventInputs(consumer)
			if err != nil || len(ops) != 1 || ops[0].Inbox != "catalog.item.created.v1" {
				t.Fatalf("consumer: %v %+v", err, ops)
			}
			rules := map[string]wire.Rule{}
			for key := range ops[0].Input {
				rules[key] = ops[0].Rules[key]
			}
			payload, err := json.Marshal(struct {
				ID     string `json:"id"`
				Detail any    `json:"detail"`
			}{"item", tc.value})
			if err != nil {
				t.Fatal(err)
			}
			fields, err := wire.DecodeFields(payload, rules)
			if (err == nil) != tc.accepted {
				t.Fatalf("DecodeFields(%s): %v", payload, err)
			}
			if tc.accepted && (fields["id"] != "item" || fields["detail"] == "") {
				t.Fatalf("decoded fields: %v", fields)
			}
			if tc.accepted && tc.typ == "[]Line" {
				var got []Line
				if err := wire.Bind(fields["detail"], &got); err != nil || len(got) != 1 || got[0].Code != "A" {
					t.Fatalf("Bind: %v %v", got, err)
				}
			}

			inv := mustInventory(t, host, producer, consumer)
			if len(inv.Unknown) != 0 || len(inv.Entries) != 3 || inv.Entries[1].Kind != "publish" || inv.Entries[1].Format != 1 {
				t.Fatal(inv.Text())
			}
			findings, err := CheckEventPolicy(inv, []byte(policyLocal), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if (len(findings) == 0) != tc.accepted {
				t.Fatalf("DecodeFields accepts %s=%t, policy findings: %+v", payload, tc.accepted, findings)
			}
			if tc.name == "renamed-list-field" && (len(findings) != 2 || findings[0].Field != "detail[].sku" || findings[1].Field != "detail[].code") {
				t.Fatal("expected nested missing and extra keys", findings)
			}
			for _, f := range findings {
				if !strings.HasPrefix(f.Kind, "field_") || f.Field == "" || tc.typ != "[]Line" && f.Field != "detail" || f.From == "" || f.To == "" {
					t.Fatalf("unexpected diagnostic: %+v", f)
				}
			}
		})
	}
}

// Content compatibility of a nonempty list does not imply that a nil
// slice encodes as an empty array. Inbox accepts absence for an optional
// collection and rejects an explicit null.
func TestEventInboxSlicePresence(t *testing.T) {
	type Line struct {
		Code string `json:"code"`
	}
	rules := map[string]wire.Rule{"detail": {Optional: true, MaxItems: 5, Items: &wire.Rule{Fields: map[string]wire.Rule{"code": {}}}}}
	for _, tc := range []struct {
		value    any
		want     string
		accepted bool
	}{
		{struct {
			Detail []Line `json:"detail"`
		}{}, `{"detail":null}`, false},
		{struct {
			Detail []Line `json:"detail"`
		}{[]Line{}}, `{"detail":[]}`, true},
		{struct {
			Detail []Line `json:"detail,omitempty"`
		}{}, `{}`, true},
	} {
		raw, err := json.Marshal(tc.value)
		if err != nil || string(raw) != tc.want {
			t.Fatalf("Marshal: %s %v", raw, err)
		}
		if _, err := wire.DecodeFields(raw, rules); (err == nil) != tc.accepted {
			t.Errorf("DecodeFields(%s): %v", raw, err)
		}
	}
}
