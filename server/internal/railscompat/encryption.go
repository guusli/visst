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
		E  string `json:"e"`
		C  bool   `json:"c"`
	} `json:"h"`
}

func (d *Decryptor) Decrypt(value string) (string, error) {
	plain, _, err := d.DecryptMode(value)
	return plain, err
}

// DecryptMode also says which key opened the value: deterministic is true for
// a column declared `encrypts ..., deterministic: true`. A value that is not
// an encrypted payload comes back as it is.
func (d *Decryptor) DecryptMode(value string) (plain string, deterministic bool, err error) {
	plain, deterministic, _, err = d.DecryptDetails(value)
	return plain, deterministic, err
}

// DecryptDetails is DecryptMode with the Ruby encoding the payload names
// ("" for UTF-8, which Rails leaves out).
func (d *Decryptor) DecryptDetails(value string) (plain string, deterministic bool, encoding string, err error) {
	if !strings.HasPrefix(value, `{"p":`) {
		return value, false, "", nil
	}
	var payload encryptedPayload
	if err := json.Unmarshal([]byte(value), &payload); err != nil {
		return value, false, "", nil
	}
	if payload.H.E != "" {
		name, err := base64.StdEncoding.DecodeString(payload.H.E)
		if err != nil {
			return "", false, "", fmt.Errorf("decrypt: encoding header: %w", err)
		}
		encoding = string(name)
	}
	plain, deterministic, err = d.open(payload)
	return plain, deterministic, encoding, err
}

func (d *Decryptor) open(payload encryptedPayload) (string, bool, error) {
	body, iv, tag, err := decodeAll(payload.P, payload.H.IV, payload.H.AT)
	if err != nil {
		return "", false, fmt.Errorf("decrypt: %w", err)
	}
	for i, key := range d.keys {
		opened, err := openGCM(key, iv, append(body, tag...))
		if err != nil {
			continue
		}
		if payload.H.C {
			inflated, err := inflate(opened)
			return inflated, i == 1, err
		}
		return string(opened), i == 1, nil
	}
	return "", false, fmt.Errorf("decrypt: no key opens the value")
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
