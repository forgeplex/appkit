package acceptance

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
)

func TestGrantRedemption(t *testing.T) {
	const spec = `version: 1
operations:
  - name: RedeemItem
    resource: catalog/v1/items
    action: redeem
    input: {token: body.token, attempt_key: body.attempt_key, choice: body.choice}
    rules:
      token: {sensitive: true, max_length: 32}
      attempt_key: {sensitive: true, max_length: 64}
    output: [receipt]
    public: true
`
	p := &manifest.Project{Kind: "domain", Domain: "catalog", Module: "example.test/catalog"}
	for _, change := range [][2]string{
		{"RedeemItem", "GetItem"}, {"body.token", "query.token"}, {"body.choice", "query.choice"},
		{"body.attempt_key", "body.id"}, {"max_length: 64", "max_length: 129"}, {"max_length: 32", "max_length: 4097"},
		{"sensitive: true, max_length: 64", "optional: true, sensitive: true, max_length: 64"},
		{"sensitive: true", "sensitive: false"}, {"[receipt]", "[attempt_key]"}, {"[receipt]", "[token]"},
		{"[receipt]", "[log_value]"}, {"public: true", "permission: catalog:get"}, {"redeem", "create"},
		{"public: true", "public: true\n    inbox: catalog.item.redeem.v1"},
	} {
		if _, err := assembly.Render(p, []byte(strings.Replace(spec, change[0], change[1], 1))); err == nil {
			t.Fatal(change)
		}
	}
	w := newWorkspace(t)
	d := w.project(t, "catalog", false, false)
	write(t, filepath.Join(d, assembly.APIFile), []byte(spec))
	if err := assembly.Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(d, "internal/catalog/usecase_redeemitem.go"), []byte(`package catalog
import ("context";"sync/atomic";"github.com/forgeplex/appkit/apperr")
type redeemItemGrant struct{ name string }
var claimed atomic.Bool
func(s *Service)resolveRedeemItemGrant(ctx context.Context,token string)(*redeemItemGrant,error){
 if token!="private"{return nil,nil}
 if claimed.Load(){return nil,apperr.PermissionDenied("revoked")}
 return &redeemItemGrant{name:"item"},nil
}
func(s *Service)redeemItem(ctx context.Context,grant *redeemItemGrant,in RedeemItemInput)(RedeemItemOutput,error){
 if grant.name!="item"||in.AttemptKey!="attempt"||in.Choice!="small"{return RedeemItemOutput{},apperr.InvalidArgument("unexpected input")}
 if !claimed.CompareAndSwap(false,true){return RedeemItemOutput{},apperr.PermissionDenied("revoked")}
 return RedeemItemOutput{Receipt:"accepted"},nil
}`))
	write(t, filepath.Join(d, "internal/catalog/usecase_redeemitem_test.go"), render(t, "managed_redeem_test.go.tmpl", nil))
	w.validate(t, d)
}
