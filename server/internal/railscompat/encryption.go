package railscompat

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Decryptor reads columns written with Active Record's `encrypts`. Like
// Rails with support_unencrypted_data, a value that is not an encrypted
// payload is returned as it is.
type Decryptor struct {
	keys [][]byte
}

func NewDecryptor(primaryKey, deterministicKey, salt string) (*Decryptor, error) {
	d := &Decryptor{}
	for _, password := range []string{primaryKey, deterministicKey} {
		key, err := deriveKey(password, salt, encryptionKeyIterations, 32)
		if err != nil {
			return nil, err
		}
		d.keys = append(d.keys, key)
	}
	return d, nil
}

type encryptedPayload struct {
	P string `json:"p"`
	H struct {
		IV string `json:"iv"`
		AT string `json:"at"`
		C  bool   `json:"c"`
	} `json:"h"`
}

func (d *Decryptor) Decrypt(value string) (string, error) {
	if !strings.HasPrefix(value, `{"p":`) {
		return value, nil
	}
	var payload encryptedPayload
	if err := json.Unmarshal([]byte(value), &payload); err != nil {
		return value, nil
	}
	body, iv, tag, err := decodeAll(payload.P, payload.H.IV, payload.H.AT)
	if err != nil {
		return "", fmt.Errorf("decrypt: %w", err)
	}
	for _, key := range d.keys {
		plain, err := openGCM(key, iv, append(body, tag...))
		if err != nil {
			continue
		}
		if payload.H.C {
			return inflate(plain)
		}
		return string(plain), nil
	}
	return "", fmt.Errorf("decrypt: no key opens the value")
}

func decodeAll(values ...string) (body, iv, tag []byte, err error) {
	out := make([][]byte, len(values))
	for i, v := range values {
		if out[i], err = base64.StdEncoding.DecodeString(v); err != nil {
			return nil, nil, nil, err
		}
	}
	return out[0], out[1], out[2], nil
}

func inflate(data []byte) (string, error) {
	reader, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("inflate: %w", err)
	}
	defer reader.Close()
	out, err := io.ReadAll(reader)
	if err != nil {
		return "", fmt.Errorf("inflate: %w", err)
	}
	return string(out), nil
}
