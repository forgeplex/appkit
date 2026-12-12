package launch

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

func TestOfflineRealm(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(k any) []byte {
		der, err := x509.MarshalPKIXPublicKey(k)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	}
	file := filepath.Join(t.TempDir(), "offline.pem")
	put := func(data []byte) {
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	blob := encode(pub)
	put(blob)
	key, err := offlineKey(file)
	if err != nil || !bytes.Equal(pub, key) {
		t.Fatal(err)
	}
	realm := oidcRealmConfig{Issuer: "https://issuer.example", Audience: "test", PublicKeyFile: &file, RequireOrg: true}
	verify := func(r oidcRealmConfig) error {
		v, err := (OIDCVerifierConfig{Realms: []oidcRealmConfig{r}}).Verifier("prod")
		if err != nil {
			return err
		}
		return v.Validate()
	}
	if err := verify(realm); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*oidcRealmConfig){
		func(x *oidcRealmConfig) { x.JWKSURL = "https://issuer.example/jwks" },
		func(x *oidcRealmConfig) { x.RequireOrg = false },
		func(x *oidcRealmConfig) { x.Issuer = "" },
		func(x *oidcRealmConfig) { x.Audience = "" },
		func(x *oidcRealmConfig) { x.PublicKeyFile = new(string) },
	} {
		x := realm
		change(&x)
		if verify(x) == nil {
			t.Fatal("accepted incomplete or ambiguous realm")
		}
	}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{[]byte("broken"), append(bytes.Clone(blob), blob...), append([]byte("extra\n"), blob...), encode(&other.PublicKey)} {
		put(data)
		if verify(realm) == nil {
			t.Fatal("accepted invalid public key file")
		}
	}
}
