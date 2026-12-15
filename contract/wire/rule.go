package wire

import (
	"errors"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/forgeplex/appkit/apperr"
)

// Rule describes a wire field. Numeric bounds are exact decimal strings.
type Rule struct {
	Optional       bool            `yaml:"optional"` // Omittable scalar, top-level body field or output object. Zero means required.
	Default        string          `yaml:"-"`
	Cursor         bool            `yaml:"-"`
	Fields         map[string]Rule `yaml:"fields"`
	Items          *Rule           `yaml:"items"`
	StringMapBytes int             `yaml:"string_map_bytes"` // Combined UTF-8 bytes of all keys and values.
	MinItems       int             `yaml:"min_items"`
	MaxItems       int             `yaml:"max_items"`
	Sensitive      bool            `yaml:"sensitive"`
	DistinctFrom   string          `yaml:"distinct_from"`
	Format         string          `yaml:"format"`
	Enum           []string        `yaml:"enum"`
	MinLength      int             `yaml:"min_length"`
	MaxLength      int             `yaml:"max_length"`
	Min            string          `yaml:"min"`
	Max            string          `yaml:"max"`
	Precision      int             `yaml:"precision"`
	Scale          int             `yaml:"scale"`
}

// Tenant keys are opaque storage keys. Never lowercase, trim or resolve them.
var tenantKeyPattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$")
var uuidPattern = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var exactPattern = regexp.MustCompile("^-?(0|[1-9][0-9]*)([.][0-9]+)?$")

func (r Rule) number(v string) *big.Rat {
	if len(v) > 128 || !exactPattern.MatchString(v) {
		return nil
	}
	whole, frac, point := strings.Cut(strings.TrimPrefix(v, "-"), ".")
	if r.Format == "integer" && point {
		return nil
	}
	if r.Format == "decimal" && (len(frac) > r.Scale || len(strings.TrimLeft(whole, "0")) > r.Precision-r.Scale) {
		return nil
	}
	n, ok := new(big.Rat).SetString(v)
	if !ok || n.Sign() == 0 && strings.HasPrefix(v, "-") {
		return nil
	}
	return n
}

// Check rejects contradictory declarations during generation.
func (r Rule) Check() error { return r.check(0) }
func (r Rule) check(depth int) error {
	invalid := errors.New("字段规则无效")
	// Composite optionality is declared at the top level of an operation.
	if r.Optional && (r.Composite() && depth != 0 || r.Sensitive && r.Fields != nil || r.DistinctFrom != "" || r.Cursor || r.Default != "") {
		return invalid
	}
	if depth > 6 || depth > 0 && (r.Sensitive || r.DistinctFrom != "") {
		return invalid
	}
	if r.Composite() {
		if r.Format != "" || r.Enum != nil || r.MinLength != 0 || r.MaxLength != 0 || r.Min != "" || r.Max != "" || r.Precision != 0 || r.Scale != 0 || r.DistinctFrom != "" {
			return invalid
		}
		if r.StringMapBytes != 0 {
			if r.StringMapBytes < 1 || r.StringMapBytes > 65536 || r.Items != nil || r.Fields != nil || r.MinItems != 0 || r.MaxItems != 0 || r.Default != "" || r.Cursor {
				return invalid
			}
			return nil
		}
		if r.Items != nil {
			if r.Items.Optional || r.Fields != nil || r.MinItems < 0 || r.MaxItems < 1 || r.MaxItems > 1000 || r.MinItems > r.MaxItems {
				return invalid
			}
			return r.Items.check(depth + 1)
		}
		if len(r.Fields) == 0 || len(r.Fields) > 64 {
			return invalid
		}
		for _, child := range r.Fields {
			if err := child.check(depth + 1); err != nil {
				return err
			}
		}
	}
	if r.MinItems != 0 || r.MaxItems != 0 {
		return invalid
	}
	if r.MinLength < 0 || r.MaxLength < 0 || r.MaxLength > 0 && r.MaxLength < r.MinLength {
		return invalid
	}
	switch r.Format {
	case "", "uuid", "tenant_key", "utc", "integer":
		if r.Precision != 0 || r.Scale != 0 {
			return invalid
		}
	case "decimal":
		if r.Precision < 1 || r.Precision > 38 || r.Scale < 0 || r.Scale > 18 || r.Scale > r.Precision {
			return invalid
		}
	default:
		return invalid
	}
	if r.Min != "" || r.Max != "" {
		if r.Format != "decimal" && r.Format != "integer" {
			return invalid
		}
		lo, hi := r.number(r.Min), r.number(r.Max)
		if r.Min != "" && lo == nil || r.Max != "" && hi == nil || lo != nil && hi != nil && lo.Cmp(hi) > 0 {
			return invalid
		}
	}
	if r.Enum != nil && len(r.Enum) == 0 {
		return invalid
	}
	seen := map[string]bool{}
	for _, v := range r.Enum {
		if seen[v] || !r.valid(v) {
			return invalid
		}
		seen[v] = true
	}
	return nil
}

func (r Rule) valid(v string) bool {
	if r.Cursor && v == "" {
		return true
	}
	if !ValidInput(v) {
		return false
	}
	n := utf8.RuneCountInString(v)
	if n < r.MinLength || r.MaxLength > 0 && n > r.MaxLength {
		return false
	}
	switch r.Format {
	case "":
		return true
	case "utc":
		t, e := time.Parse(time.RFC3339Nano, v)
		return e == nil && strings.HasSuffix(v, "Z") && v == t.UTC().Format(time.RFC3339Nano)
	case "tenant_key":
		return tenantKeyPattern.MatchString(v) && v != "00000000-0000-0000-0000-000000000000"
	case "uuid":
		return uuidPattern.MatchString(v)
	case "integer", "decimal":
		x := r.number(v)
		if x == nil {
			return false
		}
		for _, bound := range []string{r.Min, r.Max} {
			if bound == "" {
				continue
			}
			b := r.number(bound)
			if b == nil || bound == r.Min && x.Cmp(b) < 0 || bound == r.Max && x.Cmp(b) > 0 {
				return false
			}
		}
		return true
	}
	return false
}

// Validate never includes field values in errors.
func (r Rule) validateString(path, v string) error {
	if r.valid(v) && (r.Enum == nil || slices.Contains(r.Enum, v)) {
		return nil
	}
	return apperr.InvalidArgument("字段不符合契约").WithDetail("field", path)
}

// Distinct compares two validated input strings without disclosing their values.
func Distinct(path, value, other string) error {
	if value == other {
		return apperr.InvalidArgument("关联字段不能相同").WithDetail("field", path)
	}
	return nil
}
