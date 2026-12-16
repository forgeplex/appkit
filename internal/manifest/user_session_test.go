package manifest

import "testing"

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
