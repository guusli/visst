package railscompat

import (
	"bytes"
	"compress/zlib"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

// Active Record compresses a value longer than this before encrypting it.
const compressionThreshold = 140

const encryptionIVLength = 12

// ErrCompressedDeterministic is returned for a deterministic value long
// enough for Rails to compress: zlib in Go does not compress byte for byte as
// Ruby's does, so the ciphertext, which must be the same for lookups, would
// differ.
var ErrCompressedDeterministic = errors.New("a deterministic value this long is compressed by Rails, which Go cannot reproduce")

// Encrypt writes a value the way a column declared `encrypts` stores it. A
// deterministic column derives the IV from the value, so equal values give
// equal ciphertexts; any other column gets a random IV.
func (d *Decryptor) Encrypt(plain string, deterministic bool) (string, error) {
	return d.encrypt(plain, deterministic, "")
}

// EncryptBinary encrypts a value Rails holds as a binary (ASCII-8BIT)
// string, such as a request header: the payload names that encoding, so
// Rails reads it back as binary. Columns of this kind are never
// deterministic in this app.
func (d *Decryptor) EncryptBinary(plain string) (string, error) {
	return d.encrypt(plain, false, BinaryEncoding)
}

// BinaryEncoding is Ruby's name for the encoding of binary strings.
const BinaryEncoding = "ASCII-8BIT"

func (d *Decryptor) encrypt(plain string, deterministic bool, encoding string) (string, error) {
	key := d.keys[0]
	if deterministic {
		key = d.keys[1]
	}
	clear, compressed, err := compressIfWorthIt(plain, deterministic)
	if err != nil {
		return "", err
	}
	iv, err := encryptionIV(key, clear, deterministic)
	if err != nil {
		return "", err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, clear, nil)
	body, tag := sealed[:len(sealed)-gcm.Overhead()], sealed[len(sealed)-gcm.Overhead():]
	return encodeEncryptedPayload(body, iv, tag, encoding, compressed)
}

func compressIfWorthIt(plain string, deterministic bool) ([]byte, bool, error) {
	if len(plain) <= compressionThreshold {
		return []byte(plain), false, nil
	}
	if deterministic {
		return nil, false, ErrCompressedDeterministic
	}
	var buf bytes.Buffer
	writer := zlib.NewWriter(&buf)
	if _, err := writer.Write([]byte(plain)); err != nil {
		return nil, false, fmt.Errorf("compress: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, false, fmt.Errorf("compress: %w", err)
	}
	return buf.Bytes(), true, nil
}

func encryptionIV(key, clear []byte, deterministic bool) ([]byte, error) {
	if deterministic {
		mac := hmac.New(sha256.New, key)
		mac.Write(clear)
		return mac.Sum(nil)[:encryptionIVLength], nil
	}
	iv := make([]byte, encryptionIVLength)
	if _, err := rand.Read(iv); err != nil {
		return nil, fmt.Errorf("random iv: %w", err)
	}
	return iv, nil
}

// encodeEncryptedPayload is ActiveRecord::Encryption::MessageSerializer#dump:
// the headers in the order Rails writes them. The encoding is left out for
// UTF-8, as Rails does.
func encodeEncryptedPayload(body, iv, tag []byte, encoding string, compressed bool) (string, error) {
	encode := base64.StdEncoding.EncodeToString
	headers := fmt.Sprintf(`"iv":%q,"at":%q`, encode(iv), encode(tag))
	if encoding != "" {
		headers += fmt.Sprintf(`,"e":%q`, encode([]byte(encoding)))
	}
	if compressed {
		headers += `,"c":true`
	}
	payload := fmt.Sprintf(`{"p":%q,"h":{%s}}`, encode(body), headers)
	if !json.Valid([]byte(payload)) {
		return "", fmt.Errorf("encrypted payload is not valid JSON")
	}
	return payload, nil
}
