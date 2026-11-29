package kms

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
)

func mustRandomKey(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, localKeySize)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLocalKeyringDirectEncryptDecryptAndImports(t *testing.T) {
	ctx := context.Background()
	raw1 := mustRandomKey(t)
	raw2 := mustRandomKey(t)

	kr, err := NewLocalKeyring()
	if err != nil {
		t.Fatal(err)
	}
	if err := kr.ImportBase64Key("tax-id-key", "v1", base64.StdEncoding.EncodeToString(raw1), KeyStateActive); err != nil {
		t.Fatalf("ImportBase64Key: %v", err)
	}
	if err := kr.ImportHexKey("payout-key", "v1", hex.EncodeToString(raw2), KeyStateActive); err != nil {
		t.Fatalf("ImportHexKey: %v", err)
	}

	aad := []byte("tenant:mrc_001|field:tax_id")
	ver, ct, err := kr.Encrypt(ctx, "tax-id-key", []byte("123.456.789-00"), aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if ver != "v1" {
		t.Fatalf("version = %q, want v1", ver)
	}

	pt, err := kr.Decrypt(ctx, "tax-id-key", ver, ct, aad)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if string(pt) != "123.456.789-00" {
		t.Fatalf("plaintext = %q", pt)
	}

	// Empty keyVersionID falls back to embedded wire version.
	pt2, err := kr.Decrypt(ctx, "tax-id-key", "", ct, aad)
	if err != nil || string(pt2) != "123.456.789-00" {
		t.Fatalf("Decrypt with embedded version failed: %v, %q", err, pt2)
	}

	// Wrong AAD, wrong keyID, wrong version, and tampered ciphertext must fail.
	if _, err := kr.Decrypt(ctx, "tax-id-key", ver, ct, []byte("wrong-aad")); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed on wrong AAD, got %v", err)
	}
	if _, err := kr.Decrypt(ctx, "payout-key", ver, ct, aad); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed on wrong keyID, got %v", err)
	}
	if _, err := kr.Decrypt(ctx, "tax-id-key", "v2", ct, aad); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed on mismatched version, got %v", err)
	}
	tampered := append([]byte(nil), ct...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := kr.Decrypt(ctx, "tax-id-key", ver, tampered, aad); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed on tampered ciphertext, got %v", err)
	}
	if _, err := kr.Decrypt(ctx, "missing-key", ver, ct, aad); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound, got %v", err)
	}
}

func TestEnvelopeSealOpenAndZeroDowntimeRotation(t *testing.T) {
	ctx := context.Background()
	kr, err := NewLocalKeyringWithGeneratedKey("pii-master")
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := NewEnvelopeCipher(kr)
	if err != nil {
		t.Fatal(err)
	}

	aad1 := []byte("merchant:acct-1")
	aad2 := []byte("merchant:acct-2")
	payload1 := []byte("sensitive cardholder metadata and tax number 99988877766")
	payload2 := bytes.Repeat([]byte("A"), 64*1024) // 64 KiB payload

	// 1. Seal two envelopes under v1.
	env1, err := cipher.Seal(ctx, "pii-master", payload1, aad1)
	if err != nil {
		t.Fatalf("Seal 1: %v", err)
	}
	env2, err := cipher.Seal(ctx, "pii-master", payload2, aad2)
	if err != nil {
		t.Fatalf("Seal 2: %v", err)
	}
	if env1.KeyVersionID != "v1" || env2.KeyVersionID != "v1" {
		t.Fatalf("expected v1, got %q / %q", env1.KeyVersionID, env2.KeyVersionID)
	}
	if needs, active, err := cipher.NeedsRewrap(ctx, env1); err != nil || needs || active != "v1" {
		t.Fatalf("NeedsRewrap before rotation = (%v, %q, %v)", needs, active, err)
	}

	// 2. Rotate key to v2 with zero downtime.
	meta, err := kr.RotateKey(ctx, "pii-master", nil)
	if err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	if meta.ActiveVersionID != "v2" || len(meta.Versions) != 2 {
		t.Fatalf("unexpected metadata after rotation: %+v", meta)
	}
	if meta.Versions[0].State != KeyStateDecryptOnly || meta.Versions[1].State != KeyStateActive {
		t.Fatalf("unexpected version states: %+v", meta.Versions)
	}

	// Old v1 envelopes still open cleanly.
	got1, err := cipher.Open(ctx, env1, aad1)
	if err != nil || !bytes.Equal(got1, payload1) {
		t.Fatalf("Open v1 after rotation failed: err=%v len=%d", err, len(got1))
	}

	// New seals use v2 automatically.
	env3Encoded, err := cipher.SealString(ctx, "pii-master", []byte("new-secret"), aad1)
	if err != nil {
		t.Fatalf("SealString under v2: %v", err)
	}
	got3, err := cipher.OpenString(ctx, env3Encoded, aad1)
	if err != nil || string(got3) != "new-secret" {
		t.Fatalf("OpenString under v2 failed: err=%v got=%q", err, got3)
	}

	// 3. NeedsRewrap reports true for v1 envelopes; RewrapBatch upgrades them without re-encrypting payload ciphertext.
	if needs, active, err := cipher.NeedsRewrap(ctx, env1); err != nil || !needs || active != "v2" {
		t.Fatalf("NeedsRewrap after rotation = (%v, %q, %v)", needs, active, err)
	}
	env3Decoded, err := cipher.Seal(ctx, "pii-master", []byte("already-v2"), aad1)
	if err != nil {
		t.Fatal(err)
	}

	rewrappedBatch, stats, err := cipher.RewrapBatch(
		ctx,
		[]EncryptedEnvelope{env1, env2, env3Decoded},
		func(i int, _ EncryptedEnvelope) []byte {
			if i == 1 {
				return aad2
			}
			return aad1
		},
	)
	if err != nil {
		t.Fatalf("RewrapBatch: %v", err)
	}
	if stats.Total != 3 || stats.Rewrapped != 2 || stats.Unchanged != 1 {
		t.Fatalf("unexpected RewrapStats: %+v", stats)
	}
	if rewrappedBatch[0].KeyVersionID != "v2" || !bytes.Equal(rewrappedBatch[0].Ciphertext, env1.Ciphertext) {
		t.Fatalf("rewrap must upgrade version without altering payload ciphertext")
	}
	if rewrappedBatch[1].KeyVersionID != "v2" {
		t.Fatalf("expected env2 upgraded to v2, got %q", rewrappedBatch[1].KeyVersionID)
	}

	// Idempotent second rewrap is a no-op.
	again, changed, err := cipher.Rewrap(ctx, rewrappedBatch[0], aad1)
	if err != nil || changed || again.KeyVersionID != "v2" {
		t.Fatalf("expected idempotent no-op rewrap, got changed=%v err=%v", changed, err)
	}

	// 4. Retire v1: un-rewrapped env1 fails, rewrapped env1 & env2 still open cleanly!
	if err := kr.RetireKeyVersion(ctx, "pii-master", "v2"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("retiring active version should fail with ErrInvalidInput, got %v", err)
	}
	if err := kr.RetireKeyVersion(ctx, "pii-master", "v1"); err != nil {
		t.Fatalf("RetireKeyVersion v1: %v", err)
	}
	if _, err := cipher.Open(ctx, env1, aad1); !errors.Is(err, ErrVersionRetired) {
		t.Fatalf("expected ErrVersionRetired on un-rewrapped v1 envelope, got %v", err)
	}
	if pt, err := cipher.Open(ctx, rewrappedBatch[0], aad1); err != nil || !bytes.Equal(pt, payload1) {
		t.Fatalf("rewrapped v2 envelope failed to open after retiring v1: %v", err)
	}
	if pt, err := cipher.Open(ctx, rewrappedBatch[1], aad2); err != nil || !bytes.Equal(pt, payload2) {
		t.Fatalf("rewrapped 64KiB envelope failed to open after retiring v1: %v", err)
	}
}

func TestEnvelopeJSONAndValidation(t *testing.T) {
	ctx := context.Background()
	kr, err := NewLocalKeyringWithGeneratedKey("json-key")
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := NewEnvelopeCipher(kr)
	if err != nil {
		t.Fatal(err)
	}

	env, err := cipher.Seal(ctx, "json-key", []byte(`{"pan_token":"tok_123"}`), []byte("ctx"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := MarshalEnvelope(env)
	if err != nil {
		t.Fatalf("MarshalEnvelope: %v", err)
	}
	parsed, err := UnmarshalEnvelope(raw)
	if err != nil {
		t.Fatalf("UnmarshalEnvelope: %v", err)
	}
	got, err := cipher.Open(ctx, parsed, []byte("ctx"))
	if err != nil || string(got) != `{"pan_token":"tok_123"}` {
		t.Fatalf("Open roundtrip failed: err=%v got=%q", err, got)
	}

	// Wrong payload AAD fails.
	if _, err := cipher.Open(ctx, parsed, []byte("other")); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed, got %v", err)
	}

	// Invalid envelope checks.
	bad := parsed
	bad.Version = 99
	if _, err := cipher.Open(ctx, bad, []byte("ctx")); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("expected ErrInvalidEnvelope for bad version, got %v", err)
	}
}

type mockExternalKMS struct {
	mu      sync.Mutex
	active  string
	secrets map[string][]byte
}

func (m *mockExternalKMS) ProviderName() string { return "aws-kms" }

func (m *mockExternalKMS) GenerateDataKey(_ context.Context, keyID string, _ []byte) (DataKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dek := make([]byte, localKeySize)
	if _, err := rand.Read(dek); err != nil {
		return DataKey{}, err
	}
	token := "ext:" + m.active + ":" + base64.StdEncoding.EncodeToString(dek)
	m.secrets[token] = append([]byte(nil), dek...)
	return DataKey{
		KeyID:        keyID,
		KeyVersionID: m.active,
		Plaintext:    dek,
		EncryptedKey: []byte(token),
	}, nil
}

func (m *mockExternalKMS) Encrypt(_ context.Context, _ string, plaintext, _ []byte) (string, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	token := "ext:" + m.active + ":" + base64.StdEncoding.EncodeToString(plaintext)
	m.secrets[token] = append([]byte(nil), plaintext...)
	return m.active, []byte(token), nil
}

func (m *mockExternalKMS) Decrypt(_ context.Context, _, _ string, ciphertext, _ []byte) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.secrets[string(ciphertext)]
	if !ok {
		return nil, ErrDecryptionFailed
	}
	return append([]byte(nil), v...), nil
}

func (m *mockExternalKMS) ReEncrypt(_ context.Context, _, _ string, ciphertext, _ []byte) (string, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.secrets[string(ciphertext)]
	if !ok {
		return "", nil, ErrDecryptionFailed
	}
	newToken := "ext:" + m.active + ":" + base64.StdEncoding.EncodeToString(v)
	m.secrets[newToken] = append([]byte(nil), v...)
	return m.active, []byte(newToken), nil
}

func (m *mockExternalKMS) DescribeKey(_ context.Context, keyID string) (KeyMetadata, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return KeyMetadata{
		KeyID:           keyID,
		Provider:        "aws-kms",
		Algorithm:       "SYMMETRIC_DEFAULT",
		ActiveVersionID: m.active,
	}, nil
}

func TestProviderRegistryAndPluggableExternalKMS(t *testing.T) {
	ctx := context.Background()
	localKR, err := NewLocalKeyringWithGeneratedKey("local-k")
	if err != nil {
		t.Fatal(err)
	}
	ext := &mockExternalKMS{
		active:  "arn:aws:kms:us-east-1:123:key/v1",
		secrets: make(map[string][]byte),
	}

	reg := NewProviderRegistry()
	if err := reg.Register(localKR); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(ext); err != nil {
		t.Fatal(err)
	}
	p, ok := reg.Get("aws-kms")
	if !ok {
		t.Fatal("expected aws-kms provider registered")
	}

	cipher, err := NewEnvelopeCipher(p)
	if err != nil {
		t.Fatal(err)
	}
	env, err := cipher.Seal(ctx, "arn:aws:kms:us-east-1:123:key/alias", []byte("vault-or-aws"), []byte("aad"))
	if err != nil {
		t.Fatal(err)
	}
	if env.Provider != "aws-kms" {
		t.Fatalf("provider = %q", env.Provider)
	}

	ext.mu.Lock()
	ext.active = "arn:aws:kms:us-east-1:123:key/v2"
	ext.mu.Unlock()

	rewrapped, changed, err := cipher.Rewrap(ctx, env, []byte("aad"))
	if err != nil || !changed || rewrapped.KeyVersionID != "arn:aws:kms:us-east-1:123:key/v2" {
		t.Fatalf("rewrap on external provider failed: changed=%v err=%v env=%+v", changed, err, rewrapped)
	}
	pt, err := cipher.Open(ctx, rewrapped, []byte("aad"))
	if err != nil || string(pt) != "vault-or-aws" {
		t.Fatalf("open after external rewrap failed: err=%v pt=%q", err, pt)
	}
}

func TestConcurrentSealOpenRotateRewrap(t *testing.T) {
	ctx := context.Background()
	kr, err := NewLocalKeyringWithGeneratedKey("concurrent-key")
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := NewEnvelopeCipher(kr)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			aad := []byte("worker")
			for i := 0; i < 20; i++ {
				env, err := cipher.Seal(ctx, "concurrent-key", []byte("secret-data"), aad)
				if err != nil {
					errs <- err
					return
				}
				if i == 10 && worker == 0 {
					if _, err := kr.RotateKey(ctx, "concurrent-key", nil); err != nil {
						errs <- err
						return
					}
				}
				rewrapped, _, err := cipher.Rewrap(ctx, env, aad)
				if err != nil {
					errs <- err
					return
				}
				pt, err := cipher.Open(ctx, rewrapped, aad)
				if err != nil || string(pt) != "secret-data" {
					errs <- errors.New("open mismatch")
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent error: %v", err)
	}
}
