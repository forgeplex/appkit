package authn

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func FuzzCheckServiceEncoding(f *testing.F) {
	validHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","typ":"appkit-service+jwt","kid":"k1"}`))
	validPay := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"i","sub":"s","aud":"a","exp":9999999999,"iat":1,"purpose":"service"}`))
	f.Add(validHdr + "." + validPay + ".sig")
	f.Add(base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","jku":"https://evil.example"}`)) + "." + validPay + ".sig")
	f.Add(base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","alg":"none"}`)) + "." + validPay + ".sig")
	f.Add(validHdr + "." + validPay + ".sig.extra")
	f.Add("")

	allowedHeader := map[string]bool{"alg": true, "typ": true, "kid": true}
	allowedClaim := map[string]bool{
		"iss": true, "sub": true, "aud": true, "exp": true, "iat": true,
		"nbf": true, "jti": true, "purpose": true, "tid": true, "mid": true,
	}

	f.Fuzz(func(t *testing.T, raw string) {
		if err := checkServiceEncoding(raw); err != nil {
			return
		}
		parts := strings.Split(raw, ".")
		if len(parts) != 3 {
			t.Fatalf("accepted token with %d parts", len(parts))
		}
		for i, allow := range []map[string]bool{allowedHeader, allowedClaim} {
			b, err := base64.RawURLEncoding.DecodeString(parts[i])
			if err != nil {
				t.Fatalf("part %d failed base64url decode after checkServiceEncoding: %v", i, err)
			}
			dec := json.NewDecoder(bytes.NewReader(b))
			dec.UseNumber()
			var m map[string]any
			if err := dec.Decode(&m); err != nil {
				t.Fatalf("part %d failed JSON unmarshal after checkServiceEncoding: %v", i, err)
			}
			for k := range m {
				if !allow[k] {
					t.Fatalf("part %d allowed forbidden key %q in %s", i, k, b)
				}
			}
		}
	})
}
