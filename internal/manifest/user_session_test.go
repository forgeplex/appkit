package manifest

import "testing"

func TestUserSessionPolicy(t *testing.T) {
	for _, tc := range []struct {
		audience, scheme, policy string
		ok                       bool
	}{
		{"user", "", "current", true}, {"user", "", "", true}, {"user", "api", "current", false}, {"user", "", " current", false},
		{"public", "", "current", false}, {"service", "", "current", false}, {"api", "signed", "current", true},
	} {
		err := validateExposure(map[string]HTTPExposure{"catalog.Change": {Audience: tc.audience, Scheme: tc.scheme, Policy: tc.policy}})
		if (err == nil) != tc.ok {
			t.Errorf("%v: %v", tc, err)
		}
	}
}
