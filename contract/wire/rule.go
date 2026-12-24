package wire

import (
	"errors"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/forgeplex/appkit/apperr"
)

// Rule describes a wire field. Numeric bounds are exact decimal strings.
type Rule struct {
	Type           string          `yaml:"type,omitempty"`        // "", "string", "int", "int64", "float64", "bool", "raw"
	GoName         string          `yaml:"-"`                     // Explicit Go field identifier when json key differs from snake_case.
	TypeName       string          `yaml:"-"`                     // Local named struct identifier for Go code generation.
	Optional       bool            `yaml:"optional"`              // Omittable field or composite. Zero means required.
	Nullable       bool            `yaml:"nullable,omitempty"`    // Allow explicit JSON null on optional fields.
	AllowEmpty     bool            `yaml:"allow_empty,omitempty"` // Allow empty string "" on plain string fields.
	RawBytes       int             `yaml:"raw_bytes,omitempty"`   // Max UTF-8 byte length for bounded opaque JSON (Type == "raw").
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

// ScalarType returns the normalized leaf type ("string" when omitted).
func (r Rule) ScalarType() string {
	if r.Type == "" {
		return "string"
	}
	return r.Type
}

// IsTypedScalar reports whether r is a non-string JSON scalar (int, int64, float64, bool).
func (r Rule) IsTypedScalar() bool {
	switch r.Type {
	case "int", "int64", "float64", "bool":
		return true
	}
	return false
}

// IsRaw reports whether r is a bounded raw JSON value (json.RawMessage).
func (r Rule) IsRaw() bool { return r.Type == "raw" }

// Tenant keys are opaque storage keys. Never lowercase, trim or resolve them.
var tenantKeyPattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$")
var uuidPattern = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var exactPattern = regexp.MustCompile("^-?(0|[1-9][0-9]*)([.][0-9]+)?$")
var exactIntPattern = regexp.MustCompile("^-?(0|[1-9][0-9]*)$")

func (r Rule) number(v string) *big.Rat {
	if len(v) > 128 || !exactPattern.MatchString(v) {
		return nil
	}
	whole, frac, point := strings.Cut(strings.TrimPrefix(v, "-"), ".")
	if (r.Format == "integer" || r.Type == "int" || r.Type == "int64") && point {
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

func (r Rule) checkIntBound(v string) bool {
	if !exactIntPattern.MatchString(v) || v == "-0" {
		return false
	}
	bitSize := 64
	if r.Type == "int" {
		bitSize = strconv.IntSize
	}
	_, err := strconv.ParseInt(v, 10, bitSize)
	return err == nil
}

func (r Rule) inNumericBounds(x *big.Rat) bool {
	if x == nil {
		return false
	}
	for _, bound := range []struct {
		v   string
		min bool
	}{{r.Min, true}, {r.Max, false}} {
		if bound.v == "" {
			continue
		}
		b := r.number(bound.v)
		if b == nil || bound.min && x.Cmp(b) < 0 || !bound.min && x.Cmp(b) > 0 {
			return false
		}
	}
	return true
}

func (r Rule) validFloat(f float64) bool {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return false
	}
	if r.Min == "" && r.Max == "" {
		return true
	}
	return r.inNumericBounds(new(big.Rat).SetFloat64(f))
}

func (r Rule) validInt64(n int64) bool {
	if r.Min == "" && r.Max == "" {
		return true
	}
	return r.inNumericBounds(new(big.Rat).SetInt64(n))
}

// Check rejects contradictory declarations during generation.
func (r Rule) Check() error { return r.check(0) }
func (r Rule) check(depth int) error {
	invalid := errors.New("字段规则无效")
	if r.Optional && (r.Sensitive && r.Fields != nil || r.DistinctFrom != "" || r.Cursor || r.Default != "") {
		return invalid
	}
	if r.Nullable && (!r.Optional || r.Cursor || r.Default != "") {
		return invalid
	}
	if depth > 6 || depth > 0 && (r.Sensitive || r.DistinctFrom != "") {
		return invalid
	}
	if r.Composite() {
		if r.Type != "" || r.AllowEmpty || r.RawBytes != 0 || r.Format != "" || r.Enum != nil || r.MinLength != 0 || r.MaxLength != 0 || r.Min != "" || r.Max != "" || r.Precision != 0 || r.Scale != 0 || r.DistinctFrom != "" {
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
		return nil
	}
	if r.MinItems != 0 || r.MaxItems != 0 {
		return invalid
	}
	switch r.ScalarType() {
	case "string":
		if r.RawBytes != 0 {
			return invalid
		}
		if r.AllowEmpty && (r.Format != "" || r.MinLength != 0) {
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
	case "int", "int64":
		if r.Format != "" || r.Precision != 0 || r.Scale != 0 || r.MinLength != 0 || r.MaxLength != 0 || r.Enum != nil || r.AllowEmpty || r.RawBytes != 0 || r.Cursor || r.DistinctFrom != "" {
			return invalid
		}
		if r.Min != "" && !r.checkIntBound(r.Min) || r.Max != "" && !r.checkIntBound(r.Max) {
			return invalid
		}
		if r.Min != "" && r.Max != "" && r.number(r.Min).Cmp(r.number(r.Max)) > 0 {
			return invalid
		}
		return nil
	case "float64":
		if r.Format != "" || r.Precision != 0 || r.Scale != 0 || r.MinLength != 0 || r.MaxLength != 0 || r.Enum != nil || r.AllowEmpty || r.RawBytes != 0 || r.Cursor || r.DistinctFrom != "" {
			return invalid
		}
		lo, hi := r.number(r.Min), r.number(r.Max)
		if r.Min != "" && lo == nil || r.Max != "" && hi == nil || lo != nil && hi != nil && lo.Cmp(hi) > 0 {
			return invalid
		}
		return nil
	case "bool":
		if r.Format != "" || r.Precision != 0 || r.Scale != 0 || r.MinLength != 0 || r.MaxLength != 0 || r.Min != "" || r.Max != "" || r.Enum != nil || r.AllowEmpty || r.RawBytes != 0 || r.Cursor || r.DistinctFrom != "" {
			return invalid
		}
		return nil
	case "raw":
		if r.RawBytes < 1 || r.RawBytes > 65536 || r.Format != "" || r.Precision != 0 || r.Scale != 0 || r.MinLength != 0 || r.MaxLength != 0 || r.Min != "" || r.Max != "" || r.Enum != nil || r.AllowEmpty || r.Sensitive || r.Cursor || r.DistinctFrom != "" {
			return invalid
		}
		return nil
	default:
		return invalid
	}
}

func (r Rule) valid(v string) bool {
	if r.Cursor && v == "" {
		return true
	}
	if r.AllowEmpty && v == "" {
		return true
	}
	if r.AllowEmpty {
		if !ValidText(v) {
			return false
		}
	} else if !ValidInput(v) {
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
		return r.inNumericBounds(r.number(v))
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
