package kms

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

const (
	envelopeVersion   = 1
	envelopeAlgorithm = "AES-256-GCM"
)

// EncryptedEnvelope is a self-describing, JSON-serializable envelope-encrypted
// payload containing the KMS-wrapped DEK, key version metadata, and AES-256-GCM ciphertext.
type EncryptedEnvelope struct {
	Version      int       `json:"v"`
	Algorithm    string    `json:"alg"`
	Provider     string    `json:"provider"`
	KeyID        string    `json:"key_id"`
	KeyVersionID string    `json:"key_version_id"`
	EncryptedDEK []byte    `json:"encrypted_dek"`
	Nonce        []byte    `json:"nonce"`
	Ciphertext   []byte    `json:"ciphertext"`
	CreatedAt    time.Time `json:"created_at"`
}

// RewrapStats summarizes a batch key-rotation re-wrap pass.
type RewrapStats struct {
	Total     int `json:"total"`
	Rewrapped int `json:"rewrapped"`
	Unchanged int `json:"unchanged"`
}

// EnvelopeCipher performs AES-256-GCM envelope encryption, decryption, and
// zero-downtime DEK re-wrapping using a pluggable KeyProvider.
type EnvelopeCipher struct {
	provider KeyProvider
	now      func() time.Time
	rand     io.Reader
}

// NewEnvelopeCipher constructs an EnvelopeCipher backed by provider.
func NewEnvelopeCipher(provider KeyProvider) (*EnvelopeCipher, error) {
	if provider == nil {
		return nil, fmt.Errorf("%w: key provider is required", ErrInvalidInput)
	}
	return &EnvelopeCipher{
		provider: provider,
		now:      func() time.Time { return time.Now().UTC() },
		rand:     rand.Reader,
	}, nil
}

// Seal generates a fresh DEK via the KMS provider, encrypts plaintext locally
// using AES-256-GCM, wipes the plaintext DEK, and returns an EncryptedEnvelope.
func (c *EnvelopeCipher) Seal(ctx context.Context, keyID string, plaintext, aad []byte) (EncryptedEnvelope, error) {
	if c == nil || c.provider == nil {
		return EncryptedEnvelope{}, fmt.Errorf("%w: cipher is not initialized", ErrInvalidInput)
	}
	id := strings.TrimSpace(keyID)
	if id == "" {
		return EncryptedEnvelope{}, fmt.Errorf("%w: key_id is required", ErrInvalidInput)
	}

	dk, err := c.provider.GenerateDataKey(ctx, id, envelopeDEKAAD(id, aad))
	if err != nil {
		return EncryptedEnvelope{}, err
	}
	defer dk.Zero()

	if len(dk.Plaintext) != localKeySize {
		return EncryptedEnvelope{}, fmt.Errorf("%w: unexpected DEK length %d", ErrInvalidInput, len(dk.Plaintext))
	}

	block, err := aes.NewCipher(dk.Plaintext)
	if err != nil {
		return EncryptedEnvelope{}, fmt.Errorf("kms: create payload cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return EncryptedEnvelope{}, fmt.Errorf("kms: create payload GCM: %w", err)
	}
	nonce := make([]byte, localNonceSize)
	if _, err := io.ReadFull(c.rand, nonce); err != nil {
		return EncryptedEnvelope{}, fmt.Errorf("kms: generate payload nonce: %w", err)
	}

	ct := aead.Seal(nil, nonce, plaintext, envelopePayloadAAD(id, aad))
	return EncryptedEnvelope{
		Version:      envelopeVersion,
		Algorithm:    envelopeAlgorithm,
		Provider:     c.provider.ProviderName(),
		KeyID:        id,
		KeyVersionID: dk.KeyVersionID,
		EncryptedDEK: slices.Clone(dk.EncryptedKey),
		Nonce:        nonce,
		Ciphertext:   ct,
		CreatedAt:    c.now(),
	}, nil
}

// Open unwraps the envelope's DEK via the KMS provider and decrypts the payload.
func (c *EnvelopeCipher) Open(ctx context.Context, env EncryptedEnvelope, aad []byte) ([]byte, error) {
	if c == nil || c.provider == nil {
		return nil, fmt.Errorf("%w: cipher is not initialized", ErrInvalidInput)
	}
	if err := validateEnvelope(env); err != nil {
		return nil, err
	}

	dek, err := c.provider.Decrypt(ctx, env.KeyID, env.KeyVersionID, env.EncryptedDEK, envelopeDEKAAD(env.KeyID, aad))
	if err != nil {
		return nil, err
	}
	defer clear(dek)

	if len(dek) != localKeySize {
		return nil, fmt.Errorf("%w: unexpected unwrapped DEK length %d", ErrDecryptionFailed, len(dek))
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, fmt.Errorf("%w: create payload cipher: %v", ErrDecryptionFailed, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: create payload GCM: %v", ErrDecryptionFailed, err)
	}

	pt, err := aead.Open(nil, env.Nonce, env.Ciphertext, envelopePayloadAAD(env.KeyID, aad))
	if err != nil {
		return nil, fmt.Errorf("%w: payload authentication failed: %v", ErrDecryptionFailed, err)
	}
	return pt, nil
}

// NeedsRewrap checks whether env's KeyVersionID differs from the active version
// reported by the KMS provider, returning (needsRewrap, activeVersionID, err).
func (c *EnvelopeCipher) NeedsRewrap(ctx context.Context, env EncryptedEnvelope) (bool, string, error) {
	if c == nil || c.provider == nil {
		return false, "", fmt.Errorf("%w: cipher is not initialized", ErrInvalidInput)
	}
	if err := validateEnvelope(env); err != nil {
		return false, "", err
	}
	meta, err := c.provider.DescribeKey(ctx, env.KeyID)
	if err != nil {
		return false, "", err
	}
	if meta.ActiveVersionID == "" {
		return false, "", fmt.Errorf("%w: key %q has no active version", ErrKeyInactive, env.KeyID)
	}
	return env.KeyVersionID != meta.ActiveVersionID, meta.ActiveVersionID, nil
}

// Rewrap re-encrypts the envelope's DEK under the current active key version
// without modifying the payload ciphertext or exposing the plaintext DEK.
// If the envelope is already encrypted under the active version, it returns
// (env, false, nil) idempotently.
func (c *EnvelopeCipher) Rewrap(ctx context.Context, env EncryptedEnvelope, aad []byte) (EncryptedEnvelope, bool, error) {
	needs, _, err := c.NeedsRewrap(ctx, env)
	if err != nil {
		return EncryptedEnvelope{}, false, err
	}
	if !needs {
		return env, false, nil
	}

	newVer, newDEK, err := c.provider.ReEncrypt(ctx, env.KeyID, env.KeyVersionID, env.EncryptedDEK, envelopeDEKAAD(env.KeyID, aad))
	if err != nil {
		return EncryptedEnvelope{}, false, err
	}

	updated := env
	updated.Provider = c.provider.ProviderName()
	updated.KeyVersionID = newVer
	updated.EncryptedDEK = newDEK
	updated.Nonce = slices.Clone(env.Nonce)
	updated.Ciphertext = slices.Clone(env.Ciphertext)
	return updated, true, nil
}

// RewrapBatch re-wraps a slice of envelopes onto the current active key version.
// If aadFn is nil, empty AAD is used for every item.
func (c *EnvelopeCipher) RewrapBatch(
	ctx context.Context,
	envs []EncryptedEnvelope,
	aadFn func(index int, env EncryptedEnvelope) []byte,
) ([]EncryptedEnvelope, RewrapStats, error) {
	out := make([]EncryptedEnvelope, len(envs))
	stats := RewrapStats{Total: len(envs)}
	for i, env := range envs {
		var aad []byte
		if aadFn != nil {
			aad = aadFn(i, env)
		}
		updated, changed, err := c.Rewrap(ctx, env, aad)
		if err != nil {
			return nil, stats, fmt.Errorf("kms: rewrap index %d: %w", i, err)
		}
		out[i] = updated
		if changed {
			stats.Rewrapped++
		} else {
			stats.Unchanged++
		}
	}
	return out, stats, nil
}

// SealString is a convenience helper that encrypts plaintext and returns a
// base64-encoded JSON envelope string.
func (c *EnvelopeCipher) SealString(ctx context.Context, keyID string, plaintext, aad []byte) (string, error) {
	env, err := c.Seal(ctx, keyID, plaintext, aad)
	if err != nil {
		return "", err
	}
	raw, err := MarshalEnvelope(env)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// OpenString decodes a base64-encoded JSON envelope string and decrypts its payload.
func (c *EnvelopeCipher) OpenString(ctx context.Context, encoded string, aad []byte) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("%w: decode base64 envelope: %v", ErrInvalidEnvelope, err)
	}
	env, err := UnmarshalEnvelope(raw)
	if err != nil {
		return nil, err
	}
	return c.Open(ctx, env, aad)
}

// MarshalEnvelope serializes an EncryptedEnvelope to JSON.
func MarshalEnvelope(env EncryptedEnvelope) ([]byte, error) {
	if err := validateEnvelope(env); err != nil {
		return nil, err
	}
	return json.Marshal(env)
}

// UnmarshalEnvelope parses and validates a JSON-serialized EncryptedEnvelope.
func UnmarshalEnvelope(data []byte) (EncryptedEnvelope, error) {
	var env EncryptedEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return EncryptedEnvelope{}, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if err := validateEnvelope(env); err != nil {
		return EncryptedEnvelope{}, err
	}
	return env, nil
}

func validateEnvelope(env EncryptedEnvelope) error {
	if env.Version != envelopeVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrInvalidEnvelope, env.Version)
	}
	if env.Algorithm != envelopeAlgorithm {
		return fmt.Errorf("%w: unsupported algorithm %q", ErrInvalidEnvelope, env.Algorithm)
	}
	if strings.TrimSpace(env.KeyID) == "" || strings.TrimSpace(env.KeyVersionID) == "" {
		return fmt.Errorf("%w: key_id and key_version_id are required", ErrInvalidEnvelope)
	}
	if len(env.EncryptedDEK) == 0 || len(env.Nonce) != localNonceSize || len(env.Ciphertext) < 16 {
		return fmt.Errorf("%w: malformed encrypted payload fields", ErrInvalidEnvelope)
	}
	return nil
}

func envelopeDEKAAD(keyID string, callerAAD []byte) []byte {
	return buildTaggedAAD("kms-dek-v1", keyID, callerAAD)
}

func envelopePayloadAAD(keyID string, callerAAD []byte) []byte {
	return buildTaggedAAD("kms-payload-v1", keyID, callerAAD)
}

func buildTaggedAAD(tag, keyID string, callerAAD []byte) []byte {
	buf := make([]byte, 0, 8+len(tag)+len(keyID)+len(callerAAD))
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(tag)))
	buf = append(buf, lenBuf[:]...)
	buf = append(buf, tag...)
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(keyID)))
	buf = append(buf, lenBuf[:]...)
	buf = append(buf, keyID...)
	buf = append(buf, callerAAD...)
	return buf
}
