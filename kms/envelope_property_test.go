package kms_test

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/forgeplex/appkit/kms"
)

// TestEnvelopeTamperResistance verifies the authenticated encryption invariant:
// flipping any single bit in EncryptedDEK, Nonce, Ciphertext, or AAD, or
// mutating KeyID / KeyVersionID / Version / Algorithm, must always fail Open.
func TestEnvelopeTamperResistance(t *testing.T) {
	t.Parallel()
	kr, err := kms.NewLocalKeyringWithGeneratedKey("tenant-secrets")
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := kms.NewEnvelopeCipher(kr)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	plaintext := []byte(`{"api_key":"sk_live_secret_value_1234567890"}`)
	aad := []byte("tenant=t_001:resource=channel_secret")

	env, err := cipher.Seal(ctx, "tenant-secrets", plaintext, aad)
	if err != nil {
		t.Fatal(err)
	}
	got, err := cipher.Open(ctx, env, aad)
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Fatalf("baseline Open failed: err=%v", err)
	}

	cloneEnv := func() kms.EncryptedEnvelope {
		c := env
		c.EncryptedDEK = slices.Clone(env.EncryptedDEK)
		c.Nonce = slices.Clone(env.Nonce)
		c.Ciphertext = slices.Clone(env.Ciphertext)
		return c
	}

	// Flip every bit position across EncryptedDEK, Nonce, and Ciphertext.
	for i := range env.EncryptedDEK {
		c := cloneEnv()
		c.EncryptedDEK[i] ^= 0x01
		if _, err := cipher.Open(ctx, c, aad); err == nil {
			t.Fatalf("Open succeeded after flipping bit in EncryptedDEK[%d]", i)
		}
	}
	for i := range env.Nonce {
		c := cloneEnv()
		c.Nonce[i] ^= 0x80
		if _, err := cipher.Open(ctx, c, aad); err == nil {
			t.Fatalf("Open succeeded after flipping bit in Nonce[%d]", i)
		}
	}
	for i := range env.Ciphertext {
		c := cloneEnv()
		c.Ciphertext[i] ^= 0x04
		if _, err := cipher.Open(ctx, c, aad); err == nil {
			t.Fatalf("Open succeeded after flipping bit in Ciphertext[%d]", i)
		}
	}
	for i := range aad {
		badAAD := slices.Clone(aad)
		badAAD[i] ^= 0x01
		if _, err := cipher.Open(ctx, env, badAAD); err == nil {
			t.Fatalf("Open succeeded after flipping bit in AAD[%d]", i)
		}
	}

	// Metadata mutations must also fail.
	c := cloneEnv()
	c.KeyID = "other-key"
	if _, err := cipher.Open(ctx, c, aad); err == nil {
		t.Fatal("Open succeeded with mutated KeyID")
	}
	c = cloneEnv()
	c.KeyVersionID = "v999"
	if _, err := cipher.Open(ctx, c, aad); err == nil {
		t.Fatal("Open succeeded with mutated KeyVersionID")
	}
	c = cloneEnv()
	c.Version = 2
	if _, err := cipher.Open(ctx, c, aad); err == nil {
		t.Fatal("Open succeeded with mutated Version")
	}
	c = cloneEnv()
	c.Algorithm = "AES-128-ECB"
	if _, err := cipher.Open(ctx, c, aad); err == nil {
		t.Fatal("Open succeeded with mutated Algorithm")
	}
}
