package kms

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Sentinel errors returned by KMS providers and envelope helpers.
var (
	ErrInvalidInput     = errors.New("kms: invalid input")
	ErrKeyNotFound      = errors.New("kms: key not found")
	ErrVersionNotFound  = errors.New("kms: key version not found")
	ErrKeyInactive      = errors.New("kms: key version is not active for encryption")
	ErrVersionRetired   = errors.New("kms: key version is retired")
	ErrDecryptionFailed = errors.New("kms: decryption failed")
	ErrInvalidEnvelope  = errors.New("kms: invalid encrypted envelope")
)

// KeyState represents the lifecycle state of a specific key version.
type KeyState string

const (
	// KeyStateActive indicates the current primary version used for Encrypt and GenerateDataKey.
	KeyStateActive KeyState = "active"
	// KeyStateDecryptOnly indicates a previous version retained for zero-downtime Decrypt and ReEncrypt.
	KeyStateDecryptOnly KeyState = "decrypt_only"
	// KeyStateRetired indicates a decommissioned version that can no longer decrypt or re-encrypt.
	KeyStateRetired KeyState = "retired"
)

// DataKey holds a freshly generated data encryption key (DEK) and its KMS-wrapped form.
type DataKey struct {
	KeyID        string
	KeyVersionID string
	Plaintext    []byte
	EncryptedKey []byte
}

// Zero overwrites the plaintext key material in memory.
func (k *DataKey) Zero() {
	if k == nil {
		return
	}
	clear(k.Plaintext)
	k.Plaintext = nil
}

// KeyVersionInfo describes a single immutable version of a master/KEK key.
type KeyVersionInfo struct {
	VersionID string    `json:"version_id"`
	State     KeyState  `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

// KeyMetadata describes a logical KMS key and its version history.
type KeyMetadata struct {
	KeyID           string           `json:"key_id"`
	Provider        string           `json:"provider"`
	Algorithm       string           `json:"algorithm"`
	ActiveVersionID string           `json:"active_version_id"`
	Versions        []KeyVersionInfo `json:"versions"`
}

// KeyProvider is the pluggable KMS abstraction designed to support local
// keyrings as well as external KMS backends (e.g., AWS KMS, HashiCorp Vault Transit).
type KeyProvider interface {
	// ProviderName returns a stable identifier for the backend (e.g. "local", "aws-kms", "vault").
	ProviderName() string

	// GenerateDataKey creates a fresh 256-bit DEK and wraps it under the active version of keyID.
	GenerateDataKey(ctx context.Context, keyID string, aad []byte) (DataKey, error)

	// Encrypt encrypts/wraps plaintext under the active version of keyID and returns the version used.
	Encrypt(ctx context.Context, keyID string, plaintext, aad []byte) (keyVersionID string, ciphertext []byte, err error)

	// Decrypt decrypts/unwraps ciphertext using keyID and keyVersionID (or embedded version if empty).
	Decrypt(ctx context.Context, keyID, keyVersionID string, ciphertext, aad []byte) ([]byte, error)

	// ReEncrypt unwraps ciphertext under sourceVersionID and re-wraps it under the current active
	// version of keyID without returning plaintext key material to the caller.
	ReEncrypt(ctx context.Context, keyID, sourceVersionID string, ciphertext, aad []byte) (newVersionID string, newCiphertext []byte, err error)

	// DescribeKey returns metadata including the current active version and known key versions.
	DescribeKey(ctx context.Context, keyID string) (KeyMetadata, error)
}

// RotatableKeyProvider is an optional capability implemented by KMS providers
// that support programmatic key rotation and version retirement.
type RotatableKeyProvider interface {
	KeyProvider
	RotateKey(ctx context.Context, keyID string, newKeyMaterial []byte) (KeyMetadata, error)
	RetireKeyVersion(ctx context.Context, keyID, versionID string) error
}

// ProviderRegistry resolves named KeyProvider instances at runtime without
// coupling callers to concrete KMS implementations.
type ProviderRegistry struct {
	mu        sync.RWMutex
	providers map[string]KeyProvider
}

// NewProviderRegistry creates an empty ProviderRegistry.
func NewProviderRegistry() *ProviderRegistry {
	return &ProviderRegistry{
		providers: make(map[string]KeyProvider),
	}
}

// Register adds or replaces a KeyProvider under its ProviderName().
func (r *ProviderRegistry) Register(p KeyProvider) error {
	if r == nil || p == nil || p.ProviderName() == "" {
		return fmt.Errorf("%w: provider and provider name are required", ErrInvalidInput)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[p.ProviderName()] = p
	return nil
}

// Get retrieves a registered provider by name.
func (r *ProviderRegistry) Get(name string) (KeyProvider, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[name]
	return p, ok
}
