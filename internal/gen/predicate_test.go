package gen

import (
	"strings"
	"testing"
)

func TestRestrictedPredicate(t *testing.T) {
	op := Operation{Input: map[string]string{"id": "path.id", "kind": "query.kind"}}
	for _, fn := range []string{
		"func(in Input)bool{return time.Now().IsZero()}",
		"func(in Input)bool{return rand.Int()==0}",
		"func(in Input)bool{return db.Query(in.ID)==nil}",
		"func(in Input)bool{return http.Get(in.ID)==nil}",
		"func(in Input)bool{global=in.ID;return true}",
		"func(in Input)bool{return in.ID==global}",
		"func(in Input)bool{return in.Secret==in.ID}",
		"func(in Input)bool{return in.ID}",
		"func(in Input)bool{return true}",
		"func(in Input)bool{return in.ID[0]==0}",
		"func(in Other)bool{return in.ID==in.Kind}",
		"func(in Input)string{return in.ID}",
		"func(in Input)bool{return in.ID==in.Kind};func init(){}",
	} {
		op.Validate = fn
		if _, err := predicate(op); err == nil {
			t.Error(fn)
		}
	}
	op.Validate = `func(in Input)bool{return !(in.ID == "guest" && in.Kind != "read") /*private*/}`
	s, err := predicate(op)
	if err != nil || strings.Contains(s, "private") || !strings.Contains(s, "in.Kind") {
		t.Fatal(s, err)
	}
}
