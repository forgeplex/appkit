package wire

import (
	"github.com/forgeplex/appkit/apperr"
	"strings"
	"testing"
)

func TestScalarRules(t *testing.T) {
	for _, tt := range []struct {
		rule Rule
		good string
		bad  []string
	}{
		{Rule{Format: "integer", Min: "9007199254740993", Max: "9007199254740994"}, "9007199254740993", []string{"9007199254740992", "9007199254740995", "9007199254740993.0", "1e20", "01", "-0"}},
		{Rule{Format: "decimal", Precision: 5, Scale: 2, Min: "-2.01", Max: "999.99"}, "999.99", []string{"-2.02", "1000", "1.000", "1e2", "+1", "-0.00", "00.01", "1/2"}},
		{Rule{Format: "decimal", Precision: 2, Scale: 2}, "0.01", []string{"1.00", "0.001"}},
		{Rule{MinLength: 2, MaxLength: 2}, "你好", []string{"你", "你好啊"}},
		{Rule{Enum: []string{"one", "two"}}, "one", []string{"One", "three"}},
		{Rule{Format: "utc"}, "2026-01-02T03:04:05Z", []string{"2026-01-02", "2026-01-02T03:04:05+08:00", "2026-02-30T03:04:05Z"}},
		{Rule{Format: "uuid"}, "12345678-1234-4234-8234-123456789abc", []string{"12345678-1234-4234-8234-123456789ABC", "xyz"}},
	} {
		if err := tt.rule.Check(); err != nil {
			t.Fatal(tt.rule, err)
		}
		if err := tt.rule.Validate("value", tt.good); err != nil {
			t.Fatal(tt.good, err)
		}
		for _, v := range tt.bad {
			err := tt.rule.Validate("value", v)
			if !apperr.Is(err, apperr.CodeInvalidArgument) || strings.Contains(err.Error(), v) || apperr.From(err).Details()["field"] != "value" {
				t.Fatalf("%s: %v", v, err)
			}
		}
	}
	for _, r := range []Rule{{Format: "float"}, {Format: "integer", Min: "99", Max: "1"}, {Format: "decimal", Precision: 2, Scale: 3}, {Format: "decimal", Precision: 39}, {Min: "0"}, {MinLength: 3, MaxLength: 2}, {Enum: []string{"one", "one"}}, {Format: "integer", Enum: []string{"1.0"}}} {
		if r.Check() == nil {
			t.Fatal(r)
		}
	}
}
