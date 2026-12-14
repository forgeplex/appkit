package wire

import (
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/refs"
	"strings"
	"testing"
)

func TestReadUnary(t *testing.T) {
	type line struct {
		ID string `json:"id"`
	}
	type request struct {
		Name  string      `json:"name"`
		Lines []line      `json:"lines"`
		Refs  refs.Values `json:"refs"`
	}
	for _, bad := range []string{"", "null", "[]", "{}{}", "{} trailing", `{"name":"x","name":"y"}`, `{"name":"x","\u006eame":"y"}`, `{"NAME":"x"}`, `{"secret-sentinel":"x"}`, `{"lines":[{"id":null}]}`, `{"lines":[null]}`, `{"lines":[{"ID":"a"}]}`, `{"lines":[{"id":"a","id":"b"}]}`, `{"name":"\ud800"}`, `{"name":3}`, `{"name":"` + "\xff" + `"}`, `{"refs":{"order":"x","order":"y"}}`, "{}" + strings.Repeat(" ", FieldLimit-1)} {
		var dst request
		e := ReadUnary(strings.NewReader(bad), &dst)
		if !apperr.Is(e, apperr.CodeInvalidArgument) || strings.Contains(e.Error(), "secret-sentinel") {
			t.Fatalf("unexpected error for %.60q: %v", bad, e)
		}
	}
	for _, good := range []string{`{"name":"null","lines":[{"id":"a"}],"refs":{}}`, "{}" + strings.Repeat(" ", FieldLimit-2)} {
		if err := ReadUnary(strings.NewReader(good), new(request)); err != nil {
			t.Fatal(err)
		}
	}
	if ReadUnary(nil, new(request)) == nil || ReadUnary(strings.NewReader("{}"), nil) == nil || ReadUnary(nil, nil) != nil || ReadUnary(strings.NewReader(""), nil) != nil {
		t.Fatal("request presence")
	}
}

func TestReadUnaryDepth(t *testing.T) {
	for _, depth := range []int{64, 65} {
		raw := `{"body":` + strings.Repeat("[", depth-1) + "0" + strings.Repeat("]", depth-1) + "}"
		var dst struct {
			Body any `json:"body"`
		}
		if err := ReadUnary(strings.NewReader(raw), &dst); (err == nil) != (depth == 64) {
			t.Fatalf("depth %d: %v", depth, err)
		}
	}
}
