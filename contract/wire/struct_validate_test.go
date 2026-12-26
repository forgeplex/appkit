package wire

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"github.com/forgeplex/appkit/apperr"
)

func TestParseTagRule(t *testing.T) {
	r, err := ParseTagRule(reflect.TypeFor[[]string](), "names,omitempty", "min_items=1,max_items=3,dive,enum=a b c", "true")
	if err != nil || !r.Optional || !r.Sensitive || r.MinItems != 1 || r.MaxItems != 3 || r.Items == nil || !reflect.DeepEqual(r.Items.Enum, []string{"a", "b", "c"}) {
		t.Fatalf("%+v %v", r, err)
	}
	for _, tag := range []string{"dive", "min_length=x", "unknown", "max_bytes=2", "oneof=", "uuid,utc", "max_length=1,min_length=2"} {
		if _, err := ParseTagRule(reflect.TypeFor[string](), "", tag, ""); err == nil {
			t.Errorf("accepted %q", tag)
		}
	}
	type recursive struct{ Next *recursive }
	if ValidateStruct(recursive{}) == nil {
		t.Error("accepted recursive type")
	}
}

func TestValidateStruct(t *testing.T) {
	type child struct {
		Name   string `json:"name" validate:"min_length=2,max_length=4"`
		Skip   string `json:"-"`
		hidden string
	}
	type input struct {
		ID     string  `json:"id" validate:"uuid"`
		Other  string  `json:"other" validate:"distinct_from=id"`
		Time   string  `validate:"utc"`
		Amount string  `validate:"decimal,precision=4,scale=2,min=0.01"`
		Kind   string  `validate:"oneof=a b"`
		Note   string  `validate:"allow_empty"`
		Count  int     `validate:"min=1,max=3"`
		Total  int64   `validate:"min=0"`
		Rate   float64 `validate:"max=1"`
		OK     bool
		Alias  *string `validate:"nullable"`
		Limit  *int64  `validate:"min=1"`
		Items  []child `json:"items" validate:"min_items=1,max_items=2"`
		Nested *child
		Codes  []string          `validate:"dive,integer"`
		Labels map[string]string `json:"labels,omitempty" validate:"max_bytes=3"`
		Raw    json.RawMessage   `json:"raw,omitempty" validate:"nullable,max_bytes=4"`
	}
	good := input{ID: "12345678-1234-1234-1234-123456789abc", Other: "other", Time: "2025-03-26T00:00:00Z", Amount: "12.34", Kind: "a", Count: 1, Items: []child{{Name: "中文"}}, Codes: []string{"2"}, Raw: json.RawMessage("null")}
	if err := ValidateStruct(&good); err != nil {
		t.Fatalf("%v %v", err, apperr.From(err).Details())
	}
	empty := ""
	zero := int64(0)
	for key, mutate := range map[string]func(*input){
		"id":            func(x *input) { x.ID = "bad" },
		"other":         func(x *input) { x.Other = x.ID },
		"Time":          func(x *input) { x.Time = "2025-03-26T00:00:00+00:00" },
		"Amount":        func(x *input) { x.Amount = "1.234" },
		"Kind":          func(x *input) { x.Kind = "c" },
		"Count":         func(x *input) { x.Count = 4 },
		"Total":         func(x *input) { x.Total = -1 },
		"Rate":          func(x *input) { x.Rate = math.NaN() },
		"Alias":         func(x *input) { x.Alias = &empty },
		"Limit":         func(x *input) { x.Limit = &zero },
		"items":         func(x *input) { x.Items = []child{} },
		"items[0].name": func(x *input) { x.Items = []child{{Name: "a"}} },
		"Nested.name":   func(x *input) { x.Nested = &child{Name: "abcde"} },
		"Codes[0]":      func(x *input) { x.Codes = []string{"1.5"} },
		"labels":        func(x *input) { x.Labels = map[string]string{"ab": "cd"} },
		"raw":           func(x *input) { x.Raw = json.RawMessage("12345") },
	} {
		x := good
		mutate(&x)
		err := ValidateStruct(x)
		if !apperr.Is(err, apperr.CodeInvalidArgument) || apperr.From(err).Details()["field"] != key {
			t.Errorf("%s: %v", key, err)
		}
	}
	for _, v := range []any{nil, 1, (*input)(nil), struct {
		S *string `validate:"required"`
	}{}} {
		if ValidateStruct(v) == nil {
			t.Errorf("accepted %T", v)
		}
	}
	if err := ValidateOutput(good); err != nil {
		t.Fatal(err)
	}
	e := apperr.From(ValidateOutput(input{}))
	if e.Code() != "INVALID_OUTPUT" || e.Status() != 500 || e.Message() != "操作输出不符合契约" || len(e.Details()) != 0 {
		t.Fatal(e)
	}
}
