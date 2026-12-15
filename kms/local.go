package kms

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	localProviderName = "local"
	localAlgorithm    = "AES-256-GCM"
	localKeySize      = 32
	localNonceSize    = 12
	wireMagic         = "KMS1"
)

// LocalKeySeed seeds a versioned key in LocalKeyring during initialization.
type LocalKeySeed struct {
	KeyID     string
	VersionID string
	Key       []byte
	State     KeyState
	CreatedAt time.Time
}

type localKeyVersion struct {
	versionID string
	key       [localKeySize]byte
	aead      cipher.AEAD
	state     KeyState
	createdAt time.Time
	seq       uint64
}

type localKeyEntry struct {
	keyID         string
	activeVersion string
	nextSeq       uint64
	order         []string
	versions      map[string]*localKeyVersion
}

// LocalKeyring is an in-memory, thread-safe, versioned AES-256-GCM KeyProvider
// suitable for local development, deterministic testing, and config-injected KEKs.
type LocalKeyring struct {
	mu   sync.RWMutex
	keys map[string]*localKeyEntry
	now  func() time.Time
	rand io.Reader
}

// NewLocalKeyring constructs a LocalKeyring initialized with optional key seeds.
func NewLocalKeyring(seeds ...LocalKeySeed) (*LocalKeyring, error) {
	kr := &LocalKeyring{
		keys: make(map[string]*localKeyEntry),
		now:  func() time.Time { return time.Now().UTC() },
		rand: rand.Reader,
	}
	for _, seed := range seeds {
		if err := kr.AddKeyVersion(seed); err != nil {
			return nil, err
		}
	}
	return kr, nil
}

// NewLocalKeyringWithGeneratedKey constructs a LocalKeyring containing one
// freshly generated active 256-bit key under keyID (version "v1").
func NewLocalKeyringWithGeneratedKey(keyID string) (*LocalKeyring, error) {
	kr, err := NewLocalKeyring()
	if err != nil {
		return nil, err
	}
	if _, err := kr.RotateKey(context.Background(), keyID, nil); err != nil {
		return nil, err
	}
	return kr, nil
}

// ProviderName implements KeyProvider.
func (k *LocalKeyring) ProviderName() string {
	return localProviderName
}

// ImportBase64Key decodes a base64-encoded 32-byte key and registers it.
func (k *LocalKeyring) ImportBase64Key(keyID, versionID, encoded string, state KeyState) error {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return fmt.Errorf("%w: invalid base64 key: %v", ErrInvalidInput, err)
	}
	return k.AddKeyVersion(LocalKeySeed{
		KeyID:     keyID,
		VersionID: versionID,
		Key:       raw,
		State:     state,
	})
}

// ImportHexKey decodes a hex-encoded 32-byte key and registers it.
func (k *LocalKeyring) ImportHexKey(keyID, versionID, encoded string, state KeyState) error {
	raw, err := hex.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return fmt.Errorf("%w: invalid hex key: %v", ErrInvalidInput, err)
	}
	return k.AddKeyVersion(LocalKeySeed{
		KeyID:     keyID,
		VersionID: versionID,
		Key:       raw,
		State:     state,
	})
}

// AddKeyVersion registers a specific key version into the keyring.
// If state is empty or KeyStateActive, it becomes the active version for keyID
// and any previous active version is demoted to KeyStateDecryptOnly.
func (k *LocalKeyring) AddKeyVersion(seed LocalKeySeed) error {
	if k == nil {
		return fmt.Errorf("%w: nil keyring", ErrInvalidInput)
	}
	keyID := strings.TrimSpace(seed.KeyID)
	if keyID == "" {
		return fmt.Errorf("%w: key_id is required", ErrInvalidInput)
	}
	if len(seed.Key) != localKeySize {
		return fmt.Errorf("%w: key material must be %d bytes, got %d", ErrInvalidInput, localKeySize, len(seed.Key))
	}
	state := seed.State
	if state == "" {
		state = KeyStateActive
	}
	switch state {
	case KeyStateActive, KeyStateDecryptOnly, KeyStateRetired:
	default:
		return fmt.Errorf("%w: invalid key state %q", ErrInvalidInput, state)
	}

	block, err := aes.NewCipher(seed.Key)
	if err != nil {
		return fmt.Errorf("%w: create cipher: %v", ErrInvalidInput, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("%w: create GCM: %v", ErrInvalidInput, err)
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	entry, exists := k.keys[keyID]
	if !exists {
		entry = &localKeyEntry{
			keyID:    keyID,
			versions: make(map[string]*localKeyVersion),
		}
		k.keys[keyID] = entry
	}

	entry.nextSeq++
	versionID := strings.TrimSpace(seed.VersionID)
	if versionID == "" {
		versionID = fmt.Sprintf("v%d", entry.nextSeq)
	}
	if _, dup := entry.versions[versionID]; dup {
		return fmt.Errorf("%w: key %q version %q already exists", ErrInvalidInput, keyID, versionID)
	}
	if len(versionID) > 255 {
		return fmt.Errorf("%w: version_id exceeds 255 bytes", ErrInvalidInput)
	}

	createdAt := seed.CreatedAt
	if createdAt.IsZero() {
		createdAt = k.now()
	}

	ver := &localKeyVersion{
		versionID: versionID,
		aead:      aead,
		state:     state,
		createdAt: createdAt.UTC(),
		seq:       entry.nextSeq,
	}
	copy(ver.key[:], seed.Key)

	if state == KeyStateActive {
		if entry.activeVersion != "" {
			if prev, ok := entry.versions[entry.activeVersion]; ok && prev.state == KeyStateActive {
				prev.state = KeyStateDecryptOnly
			}
		}
		entry.activeVersion = versionID
	}

	entry.versions[versionID] = ver
	entry.order = append(entry.order, versionID)
	return nil
}

// GenerateDataKey implements KeyProvider.
func (k *LocalKeyring) GenerateDataKey(ctx context.Context, keyID string, aad []byte) (DataKey, error) {
	if err := ctx.Err(); err != nil {
		return DataKey{}, err
	}
	dek := make([]byte, localKeySize)
	if _, err := io.ReadFull(k.rand, dek); err != nil {
		return DataKey{}, fmt.Errorf("kms: generate dek: %w", err)
	}
	versionID, wrapped, err := k.Encrypt(ctx, keyID, dek, aad)
	if err != nil {
		clear(dek)
		return DataKey{}, err
	}
	return DataKey{
		KeyID:        strings.TrimSpace(keyID),
		KeyVersionID: versionID,
		Plaintext:    dek,
		EncryptedKey: wrapped,
	}, nil
}

// Encrypt implements KeyProvider using the active version of keyID.
func (k *LocalKeyring) Encrypt(ctx context.Context, keyID string, plaintext, aad []byte) (string, []byte, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	id := strings.TrimSpace(keyID)
	if id == "" {
		return "", nil, fmt.Errorf("%w: key_id is required", ErrInvalidInput)
	}

	k.mu.RLock()
	entry, ok := k.keys[id]
	if !ok {
		k.mu.RUnlock()
		return "", nil, fmt.Errorf("%w: %s", ErrKeyNotFound, id)
	}
	ver := entry.versions[entry.activeVersion]
	if ver == nil || ver.state != KeyStateActive {
		k.mu.RUnlock()
		return "", nil, fmt.Errorf("%w: %s", ErrKeyInactive, id)
	}
	versionID := ver.versionID
	aead := ver.aead
	k.mu.RUnlock()

	ct, err := k.sealWithVersion(id, versionID, aead, plaintext, aad)
	if err != nil {
		return "", nil, err
	}
	return versionID, ct, nil
}

// Decrypt implements KeyProvider. If keyVersionID is empty, the version ID is
// extracted from the wrapped ciphertext header.
func (k *LocalKeyring) Decrypt(ctx context.Context, keyID, keyVersionID string, ciphertext, aad []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(keyID)
	if id == "" {
		return nil, fmt.Errorf("%w: key_id is required", ErrInvalidInput)
	}

	embeddedVer, nonce, sealed, err := unpackWireCiphertext(ciphertext)
	if err != nil {
		return nil, err
	}
	verID := strings.TrimSpace(keyVersionID)
	if verID == "" {
		verID = embeddedVer
	} else if verID != embeddedVer {
		return nil, fmt.Errorf("%w: version mismatch (requested %q, ciphertext %q)", ErrDecryptionFailed, verID, embeddedVer)
	}

	k.mu.RLock()
	entry, ok := k.keys[id]
	if !ok {
		k.mu.RUnlock()
		return nil, fmt.Errorf("%w: %s", ErrKeyNotFound, id)
	}
	ver, ok := entry.versions[verID]
	if !ok {
		k.mu.RUnlock()
		return nil, fmt.Errorf("%w: %s/%s", ErrVersionNotFound, id, verID)
	}
	if ver.state == KeyStateRetired {
		k.mu.RUnlock()
		return nil, fmt.Errorf("%w: %s/%s", ErrVersionRetired, id, verID)
	}
	aead := ver.aead
	k.mu.RUnlock()

	pt, err := aead.Open(nil, nonce, sealed, bindLocalAAD(id, verID, aad))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	return pt, nil
}

// ReEncrypt implements KeyProvider by unwrapping under sourceVersionID and
// re-wrapping under the currently active version of keyID in a single locked step.
func (k *LocalKeyring) ReEncrypt(ctx context.Context, keyID, sourceVersionID string, ciphertext, aad []byte) (string, []byte, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	id := strings.TrimSpace(keyID)
	if id == "" {
		return "", nil, fmt.Errorf("%w: key_id is required", ErrInvalidInput)
	}

	embeddedVer, nonce, sealed, err := unpackWireCiphertext(ciphertext)
	if err != nil {
		return "", nil, err
	}
	srcVerID := strings.TrimSpace(sourceVersionID)
	if srcVerID == "" {
		srcVerID = embeddedVer
	} else if srcVerID != embeddedVer {
		return "", nil, fmt.Errorf("%w: source version mismatch (requested %q, ciphertext %q)", ErrDecryptionFailed, srcVerID, embeddedVer)
	}

	k.mu.RLock()
	entry, ok := k.keys[id]
	if !ok {
		k.mu.RUnlock()
		return "", nil, fmt.Errorf("%w: %s", ErrKeyNotFound, id)
	}
	srcVer, ok := entry.versions[srcVerID]
	if !ok {
		k.mu.RUnlock()
		return "", nil, fmt.Errorf("%w: %s/%s", ErrVersionNotFound, id, srcVerID)
	}
	if srcVer.state == KeyStateRetired {
		k.mu.RUnlock()
		return "", nil, fmt.Errorf("%w: %s/%s", ErrVersionRetired, id, srcVerID)
	}
	dstVer := entry.versions[entry.activeVersion]
	if dstVer == nil || dstVer.state != KeyStateActive {
		k.mu.RUnlock()
		return "", nil, fmt.Errorf("%w: %s", ErrKeyInactive, id)
	}
	srcAEAD := srcVer.aead
	dstAEAD := dstVer.aead
	dstVerID := dstVer.versionID
	k.mu.RUnlock()

	pt, err := srcAEAD.Open(nil, nonce, sealed, bindLocalAAD(id, srcVerID, aad))
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	defer clear(pt)

	reencrypted, err := k.sealWithVersion(id, dstVerID, dstAEAD, pt, aad)
	if err != nil {
		return "", nil, err
	}
	return dstVerID, reencrypted, nil
}

// DescribeKey implements KeyProvider.
func (k *LocalKeyring) DescribeKey(ctx context.Context, keyID string) (KeyMetadata, error) {
	if err := ctx.Err(); err != nil {
		return KeyMetadata{}, err
	}
	id := strings.TrimSpace(keyID)
	if id == "" {
		return KeyMetadata{}, fmt.Errorf("%w: key_id is required", ErrInvalidInput)
	}

	k.mu.RLock()
	defer k.mu.RUnlock()
	entry, ok := k.keys[id]
	if !ok {
		return KeyMetadata{}, fmt.Errorf("%w: %s", ErrKeyNotFound, id)
	}
	return entry.metadata(), nil
}

// RotateKey creates or registers a new active key version for keyID while
// keeping prior active versions in KeyStateDecryptOnly for zero-downtime rotation.
// If newKeyMaterial is empty, a cryptographically random 256-bit key is generated.
func (k *LocalKeyring) RotateKey(ctx context.Context, keyID string, newKeyMaterial []byte) (KeyMetadata, error) {
	return k.RotateKeyWithVersion(ctx, keyID, "", newKeyMaterial)
}

// RotateKeyWithVersion behaves like RotateKey with an optional explicit versionID.
func (k *LocalKeyring) RotateKeyWithVersion(ctx context.Context, keyID, versionID string, newKeyMaterial []byte) (KeyMetadata, error) {
	if err := ctx.Err(); err != nil {
		return KeyMetadata{}, err
	}
	material := slices.Clone(newKeyMaterial)
	if len(material) == 0 {
		material = make([]byte, localKeySize)
		if _, err := io.ReadFull(k.rand, material); err != nil {
			return KeyMetadata{}, fmt.Errorf("kms: generate rotation key: %w", err)
		}
	}
	defer clear(material)

	if err := k.AddKeyVersion(LocalKeySeed{
		KeyID:     keyID,
		VersionID: versionID,
		Key:       material,
		State:     KeyStateActive,
	}); err != nil {
		return KeyMetadata{}, err
	}
	return k.DescribeKey(ctx, keyID)
}

// RetireKeyVersion marks a non-active key version as KeyStateRetired so it can
// no longer be used for Decrypt or ReEncrypt.
func (k *LocalKeyring) RetireKeyVersion(ctx context.Context, keyID, versionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := strings.TrimSpace(keyID)
	verID := strings.TrimSpace(versionID)
	if id == "" || verID == "" {
		return fmt.Errorf("%w: key_id and version_id are required", ErrInvalidInput)
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	entry, ok := k.keys[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrKeyNotFound, id)
	}
	ver, ok := entry.versions[verID]
	if !ok {
		return fmt.Errorf("%w: %s/%s", ErrVersionNotFound, id, verID)
	}
	if entry.activeVersion == verID || ver.state == KeyStateActive {
		return fmt.Errorf("%w: cannot retire active version %s/%s", ErrInvalidInput, id, verID)
	}
	ver.state = KeyStateRetired
	ver.aead = nil
	clear(ver.key[:])
	return nil
}

func (e *localKeyEntry) metadata() KeyMetadata {
	versions := make([]KeyVersionInfo, 0, len(e.order))
	for _, vid := range e.order {
		v := e.versions[vid]
		versions = append(versions, KeyVersionInfo{
			VersionID: v.versionID,
			State:     v.state,
			CreatedAt: v.createdAt,
		})
	}
	return KeyMetadata{
		KeyID:           e.keyID,
		Provider:        localProviderName,
		Algorithm:       localAlgorithm,
		ActiveVersionID: e.activeVersion,
		Versions:        versions,
	}
}

func (k *LocalKeyring) sealWithVersion(keyID, versionID string, aead cipher.AEAD, plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, localNonceSize)
	if _, err := io.ReadFull(k.rand, nonce); err != nil {
		return nil, fmt.Errorf("kms: generate nonce: %w", err)
	}
	sealed := aead.Seal(nil, nonce, plaintext, bindLocalAAD(keyID, versionID, aad))

	out := make([]byte, 0, len(wireMagic)+1+len(versionID)+len(nonce)+len(sealed))
	out = append(out, wireMagic...)
	out = append(out, byte(len(versionID)))
	out = append(out, versionID...)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

func unpackWireCiphertext(raw []byte) (versionID string, nonce, sealed []byte, err error) {
	minLen := len(wireMagic) + 1 + 1 + localNonceSize + 16
	if len(raw) < minLen || string(raw[:len(wireMagic)]) != wireMagic {
		return "", nil, nil, fmt.Errorf("%w: malformed ciphertext header", ErrDecryptionFailed)
	}
	verLen := int(raw[len(wireMagic)])
	headerEnd := len(wireMagic) + 1 + verLen
	if verLen == 0 || len(raw) < headerEnd+localNonceSize+16 {
		return "", nil, nil, fmt.Errorf("%w: malformed versioned ciphertext", ErrDecryptionFailed)
	}
	versionID = string(raw[len(wireMagic)+1 : headerEnd])
	nonce = raw[headerEnd : headerEnd+localNonceSize]
	sealed = raw[headerEnd+localNonceSize:]
	return versionID, nonce, sealed, nil
}

func bindLocalAAD(keyID, versionID string, callerAAD []byte) []byte {
	buf := make([]byte, 0, 8+len(keyID)+len(versionID)+len(callerAAD))
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(keyID)))
	buf = append(buf, lenBuf[:]...)
	buf = append(buf, keyID...)
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(versionID)))
	buf = append(buf, lenBuf[:]...)
	buf = append(buf, versionID...)
	buf = append(buf, callerAAD...)
	return buf
}
