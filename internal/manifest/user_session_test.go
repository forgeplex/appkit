package manifest

import (
	"strings"
	"testing"
)

func TestUserSessionPolicy(t *testing.T) {
	for _, tc := range []struct {
		audience, scheme, policy string
		ok                       bool
	}{
		{"user", "", "current", false}, {"user", "", "", true}, {"user", "api", "current", false}, {"user", "", " current", false},
		{"public", "", "current", false}, {"service", "", "current", false}, {"api", "signed", "current", false},
	} {
		err := validateExposure(map[string]HTTPExposure{"catalog.Change": {Audience: tc.audience, Scheme: tc.scheme, Policy: tc.policy}})
		if (err == nil) != tc.ok {
			t.Errorf("%v: %v", tc, err)
		}
	}
}

func TestAPIProvider(t *testing.T) {
	if err := validateExposure(map[string]HTTPExposure{"items.Send": {Audience: "user", Provider: "sessions", Policy: "current"}}); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"", "all", "one,two", " two", "two ", "gateway-one"} {
		b := HTTPExposure{Audience: "api", Scheme: "signed", Policy: "approve", Provider: provider}
		err := validateExposure(map[string]HTTPExposure{"items.Send": b})
		if (err == nil) != (provider == "gateway-one") {
			t.Errorf("provider=%q err=%v", provider, err)
		}
	}
	for _, aud := range []string{"user", "service", "public"} {
		if validateExposure(map[string]HTTPExposure{"items.Send": {Audience: aud, Provider: "gateway"}}) == nil {
			t.Errorf("accepted %s", aud)
		}
	}
}

func TestExposurePresets(t *testing.T) {
	const signed = "catalog.Read: {audience: api, provider: primary, scheme: signed, policy: read}"
	const child = "catalog.Read: {audience: api, provider: regional, scheme: signed, policy: read}"
	const valid = `version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop: {mode: postgres, exposurePresets: {region: reader}, exposure: {` + signed + `}}
  reader: {mode: postgres, exposure: {` + child + `}}
  empty: {mode: postgres}
  worker: {mode: command}
  embedded: {mode: embedded, requestGuard: true, exposure: {` + child + `}}
`
	if _, err := ParseV2([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"{region: reader}", "{}"}, {"region: reader", "region: shop"},
		{"region: reader", "all: reader"}, {"region: reader", "'a,b': reader"},
		{"region: reader", "region: unknown"}, {"region: reader", "region: empty"},
		{"region: reader", "region: worker"}, {"region: reader", "region: embedded"},
		{"region: reader", "region: reader, twin: reader"},
		{"reader: {mode:", "reader: {exposurePresets: {nested: shop}, mode:"},
		{"reader: {mode:", "reader: {requestGuard: true, mode:"},
		{child, "catalog.Read: {audience: public}"},
		{child, strings.Replace(child, "signed", "token", 1)},
		{child, strings.Replace(child, "policy: read", "policy: list", 1)},
		{child, strings.Replace(child, "catalog.Read", "catalog.List", 1)},
	} {
		input := strings.Replace(valid, change[0], change[1], 1)
		if _, err := ParseV2([]byte(input)); err == nil || !strings.Contains(err.Error(), "exposurePresets") {
			t.Fatalf("%q: %v", change, err)
		}
	}
}
