package authn

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/forgeplex/appkit/contract"
)

const (
	defaultCredentialRefreshAhead = 5 * time.Second
	defaultCredentialMaxEntries   = 4096
)

// ParseServicePublicKey parses an Ed25519 service public key from either a
// single PKIX "PUBLIC KEY" PEM block or strict standard base64 32-byte raw key.
func ParseServicePublicKey(raw string) (ed25519.PublicKey, error) {
	raw = strings.TrimSpace(raw)
	if block, rest := pem.Decode([]byte(raw)); block != nil {
		if !strings.HasPrefix(raw, "-----BEGIN PUBLIC KEY-----") || block.Type != "PUBLIC KEY" || len(strings.TrimSpace(string(rest))) != 0 || len(block.Headers) != 0 {
			return nil, errors.New("service public_key must be one PKIX PUBLIC KEY PEM block")
		}
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, errors.New("service public_key is not valid PKIX")
		}
		pub, ok := key.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, errors.New("service public_key must be Ed25519")
		}
		return pub, nil
	}
	pub, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("service public_key must be base64 Ed25519 or PKIX PUBLIC KEY PEM")
	}
	return ed25519.PublicKey(pub), nil
}

// ParseEd25519PrivateKeyPEM parses a single PKCS#8 PEM block containing an Ed25519 private key.
func ParseEd25519PrivateKeyPEM(raw []byte) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(string(raw))
	block, rest := pem.Decode([]byte(trimmed))
	if block == nil || block.Type != "PRIVATE KEY" || len(strings.TrimSpace(string(rest))) != 0 || len(block.Headers) != 0 {
		return nil, errors.New("service private key must be one PKCS8 PRIVATE KEY PEM block")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS8 service key: %w", err)
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok || len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("service key must be Ed25519 private key")
	}
	return priv, nil
}

// LoadEd25519PrivateKey reads and parses an Ed25519 PKCS#8 PEM private key from path.
func LoadEd25519PrivateKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read service key %q: %w", path, err)
	}
	priv, err := ParseEd25519PrivateKeyPEM(raw)
	if err != nil {
		return nil, fmt.Errorf("service key %q: %w", path, err)
	}
	return priv, nil
}

// CachingServiceCredentialOptions configures CachingServiceCredentialProvider.
type CachingServiceCredentialOptions struct {
	// CacheTTL optionally caps how long a signed service JWT is reused.
	// When zero or negative, tokens are cached until ExpiresAt - RefreshAhead.
	CacheTTL time.Duration
	// RefreshAhead specifies how early before token expiry a cached token must
	// be refreshed. Defaults to 5s when <= 0.
	RefreshAhead time.Duration
	// MaxEntries bounds the in-memory cache map size. Defaults to 4096 when <= 0.
	MaxEntries int
	// Now overrides the clock source (defaults to time.Now).
	Now func() time.Time
}

type cachedServiceCredential struct {
	cred      contract.ServiceCredential
	refreshAt time.Time
}

// CachingServiceCredentialProvider implements contract.ServiceCredentialProvider
// by signing service JWTs via ServiceSigner and caching them per
// (audience, partition, tenantID) tuple until before expiry.
type CachingServiceCredentialProvider struct {
	signer       *ServiceSigner
	cacheTTL     time.Duration
	refreshAhead time.Duration
	maxEntries   int
	now          func() time.Time

	mu    sync.RWMutex
	cache map[string]cachedServiceCredential
}

var _ contract.ServiceCredentialProvider = (*CachingServiceCredentialProvider)(nil)

// NewCachingServiceCredentialProvider constructs a CachingServiceCredentialProvider.
func NewCachingServiceCredentialProvider(signer *ServiceSigner, opts CachingServiceCredentialOptions) (*CachingServiceCredentialProvider, error) {
	if signer == nil || len(signer.key) != ed25519.PrivateKeySize {
		return nil, errors.New("authn: service signer is required")
	}
	refreshAhead := opts.RefreshAhead
	if refreshAhead <= 0 {
		refreshAhead = defaultCredentialRefreshAhead
	}
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultCredentialMaxEntries
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &CachingServiceCredentialProvider{
		signer:       signer,
		cacheTTL:     opts.CacheTTL,
		refreshAhead: refreshAhead,
		maxEntries:   maxEntries,
		now:          nowFn,
		cache:        make(map[string]cachedServiceCredential),
	}, nil
}

// ServiceCredential returns a cached valid service credential or signs a fresh one.
func (p *CachingServiceCredentialProvider) ServiceCredential(ctx context.Context, scope contract.ServiceScope) (contract.ServiceCredential, error) {
	if err := ctx.Err(); err != nil {
		return contract.ServiceCredential{}, err
	}
	if p == nil || p.signer == nil {
		return contract.ServiceCredential{}, errors.New("authn: nil CachingServiceCredentialProvider")
	}
	key := scope.Audience + "\x00" + scope.Partition + "\x00" + scope.TenantID
	now := p.now()

	p.mu.RLock()
	if entry, ok := p.cache[key]; ok && now.Before(entry.refreshAt) && now.Before(entry.cred.ExpiresAt) {
		p.mu.RUnlock()
		return entry.cred, nil
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return contract.ServiceCredential{}, err
	}
	now = p.now()
	if entry, ok := p.cache[key]; ok && now.Before(entry.refreshAt) && now.Before(entry.cred.ExpiresAt) {
		return entry.cred, nil
	}

	tok, exp, err := p.signer.SignWithExpiry(ctx, scope.Audience, ServiceDelegation{
		Partition: scope.Partition,
		TenantID:  scope.TenantID,
	})
	if err != nil {
		return contract.ServiceCredential{}, err
	}
	cred := contract.ServiceCredential{
		Token:     tok,
		ExpiresAt: exp,
	}
	refreshAt := exp.Add(-p.refreshAhead)
	if p.cacheTTL > 0 {
		ttlLimit := now.Add(p.cacheTTL)
		if ttlLimit.Before(refreshAt) {
			refreshAt = ttlLimit
		}
	}
	if refreshAt.After(now) && exp.After(now) {
		if len(p.cache) >= p.maxEntries {
			for k, v := range p.cache {
				if !now.Before(v.refreshAt) || !now.Before(v.cred.ExpiresAt) {
					delete(p.cache, k)
				}
			}
			if len(p.cache) >= p.maxEntries {
				clear(p.cache)
			}
		}
		p.cache[key] = cachedServiceCredential{
			cred:      cred,
			refreshAt: refreshAt,
		}
	}
	return cred, nil
}
