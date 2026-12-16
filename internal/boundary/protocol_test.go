package boundary

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
)

func TestIndependentProtocolApproval(t *testing.T) {
	const first = "      - {pattern: GET /alpha/export, permission: alpha:read}\n"
	const report = "  - name: Report\n    routes:\n"
	const extra = "      - {pattern: GET /alpha/report, public: true}\n"
	const signed = "      - {pattern: POST /alpha/notify, scheme: signing, policy: notify}\n"
	routes := func(option, bindings string) string {
		return option + "    routes:\n" + bindings
	}
	update := func(dir, group string) {
		t.Helper()
		write(t, dir, ".appkit.yml", decl+"postgres: true\n")
		api := "version: 1\noperations: []\nprotocols:\n  - name: Export\n" + group
		write(t, dir, assembly.APIFile, api)
		if err := assembly.Generate(t.Context(), dir, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, before, after string
	}{
		{"new public route", routes("", first), routes("", first+report+extra)},
		{"new protected adapter route", routes("", first), routes("", first+report+strings.Replace(extra, "public: true", "permission: alpha:read", 1))},
		{"exclusion removed", routes("    unless: HideExport\n", extra), routes("", extra)},
		{"exclusion changed", routes("    unless: HideExport\n", extra), routes("    unless: HideReports\n", extra)},
		{"callback changed", routes("    when: EnableNotify\n", signed), routes("    when: EnableV2\n", signed)},
		{"permission named public", routes("", strings.Replace(extra, "public: true", "permission: public", 1)), routes("", extra)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := checkout(t), checkout(t)
			update(a, tc.before)
			update(b, tc.before)
			same, err := Compare(ctx, a, b)
			if err != nil || same.Require("") != nil {
				t.Fatalf("unchanged protocol: %v %v", same, err)
			}
			update(b, tc.after)
			diff, err := Compare(ctx, a, b)
			if err != nil || diff.Require("") == nil || diff.Require(diff.Digest) != nil || !strings.Contains(strings.Join(diff.Changes, " "), "访问 ") {
				t.Fatalf("expected independent review: %v %v", diff, err)
			}
		})
	}
}
