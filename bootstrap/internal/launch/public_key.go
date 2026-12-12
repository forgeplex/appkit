package launch

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// offlineKey accepts a single PKIX Ed25519 public key from the operator's
// mounted file. Resolve symlinks before opening the containing directory.
func offlineKey(file string) (ed25519.PublicKey, error) {
	if file == "" {
		return nil, errors.New("security.oidc.public_key_file 不能为空")
	}
	path, err := filepath.EvalSymlinks(file)
	if err != nil {
		return nil, fmt.Errorf("security.oidc.public_key_file: %w", err)
	}
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("security.oidc.public_key_file: %w", err)
	}
	raw, readErr := dir.ReadFile(filepath.Base(path))
	if err := errors.Join(readErr, dir.Close()); err != nil {
		return nil, fmt.Errorf("security.oidc.public_key_file: %w", err)
	}
	raw = bytes.TrimSpace(raw)
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "PUBLIC KEY" || len(block.Headers) != 0 || len(bytes.TrimSpace(rest)) != 0 || !bytes.HasPrefix(raw, []byte("-----BEGIN PUBLIC KEY-----")) || bytes.Count(raw, []byte("-----BEGIN ")) != 1 {
		return nil, errors.New("security.oidc.public_key_file 须为单个 PKIX PUBLIC KEY PEM 块")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("security.oidc.public_key_file: %w", err)
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("security.oidc.public_key_file 要求 Ed25519 公钥")
	}
	return pub, nil
}
