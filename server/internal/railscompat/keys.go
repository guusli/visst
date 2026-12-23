// Package railscompat reads and writes what Rails stores in cookies and
// encrypted columns, so the Go API can serve requests next to Rails.
package railscompat

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// Rails.application.key_generator uses 1000 iterations; a bare
// ActiveSupport::KeyGenerator, as Active Record encryption uses, 2**16.
const (
	appKeyIterations        = 1000
	encryptionKeyIterations = 1 << 16
)

func deriveKey(secret, salt string, iterations, length int) ([]byte, error) {
	key, err := pbkdf2.Key(sha256.New, secret, []byte(salt), iterations, length)
	if err != nil {
		return nil, fmt.Errorf("derive key for %q: %w", salt, err)
	}
	return key, nil
}

// DerivedEncryptionKeys mirrors ActiveRecordEncryptionConfig.derived_keys: a
// self-hosted install without explicit keys derives them from SECRET_KEY_BASE.
func DerivedEncryptionKeys(secretKeyBase string) (primary, deterministic, salt string) {
	derive := func(name string) string {
		sum := sha256.Sum256([]byte(secretKeyBase + ":" + name))
		return hex.EncodeToString(sum[:])[:64]
	}
	return derive("primary_key"), derive("deterministic_key"), derive("key_derivation_salt")
}
