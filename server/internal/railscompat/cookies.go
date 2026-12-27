package railscompat

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

var ErrInvalidCookie = errors.New("invalid cookie")

// Cookies signs and encrypts cookies the way Rails 8 does with
// load_defaults 8.1: JSON envelopes, SHA1 HMAC for signed cookies and
// AES-256-GCM for encrypted ones.
type Cookies struct {
	signKey    []byte
	encryptKey []byte
}

func NewCookies(secretKeyBase string) (*Cookies, error) {
	signKey, err := deriveKey(secretKeyBase, "signed cookie", appKeyIterations, 64)
	if err != nil {
		return nil, err
	}
	encryptKey, err := deriveKey(secretKeyBase, "authenticated encrypted cookie", appKeyIterations, 32)
	if err != nil {
		return nil, err
	}
	return &Cookies{signKey: signKey, encryptKey: encryptKey}, nil
}

type envelope struct {
	Rails struct {
		Message string  `json:"message"`
		Exp     *string `json:"exp"`
		Pur     string  `json:"pur"`
	} `json:"_rails"`
}

// VerifySigned returns the JSON value of a cookie Rails wrote with
// cookies.signed[name].
func (c *Cookies) VerifySigned(name, raw string) (json.RawMessage, error) {
	value, err := url.PathUnescape(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCookie, err)
	}
	data, digest, ok := strings.Cut(value, "--")
	if !ok {
		return nil, ErrInvalidCookie
	}
	mac := hmac.New(sha1.New, c.signKey)
	mac.Write([]byte(data))
	expected := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(digest)) != 1 {
		return nil, ErrInvalidCookie
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCookie, err)
	}
	return openEnvelope(decoded, "cookie."+name)
}

// SignCookie writes a value VerifySigned and Rails' cookies.signed[name]
// read, until expires.
func (c *Cookies) SignCookie(name string, value any, expires time.Time) (string, error) {
	message, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode cookie %s: %w", name, err)
	}
	var env envelope
	env.Rails.Message = base64.StdEncoding.EncodeToString(message)
	exp := expires.UTC().Format("2006-01-02T15:04:05.000Z")
	env.Rails.Exp = &exp
	env.Rails.Pur = "cookie." + name
	plain, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("encode cookie %s: %w", name, err)
	}
	data := base64.StdEncoding.EncodeToString(plain)
	mac := hmac.New(sha1.New, c.signKey)
	mac.Write([]byte(data))
	return url.QueryEscape(data + "--" + hex.EncodeToString(mac.Sum(nil))), nil
}

// DecryptCookie returns the JSON value of a cookie Rails wrote with
// cookies.encrypted[name], such as the session cookie.
func (c *Cookies) DecryptCookie(name, raw string) (json.RawMessage, error) {
	value, err := url.PathUnescape(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCookie, err)
	}
	parts := strings.Split(value, "--")
	if len(parts) != 3 {
		return nil, ErrInvalidCookie
	}
	decoded := make([][]byte, 3)
	for i, part := range parts {
		if decoded[i], err = base64.StdEncoding.DecodeString(part); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidCookie, err)
		}
	}
	plain, err := openGCM(c.encryptKey, decoded[1], append(decoded[0], decoded[2]...))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCookie, err)
	}
	return openEnvelope(plain, "cookie."+name)
}

// EncryptCookie writes a value Rails reads with cookies.encrypted[name].
func (c *Cookies) EncryptCookie(name string, value any) (string, error) {
	message, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode cookie %s: %w", name, err)
	}
	var env envelope
	env.Rails.Message = base64.StdEncoding.EncodeToString(message)
	env.Rails.Pur = "cookie." + name
	plain, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("encode cookie %s: %w", name, err)
	}
	gcm, err := newGCM(c.encryptKey)
	if err != nil {
		return "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return "", fmt.Errorf("cookie iv: %w", err)
	}
	sealed := gcm.Seal(nil, iv, plain, nil)
	body, tag := sealed[:len(sealed)-gcm.Overhead()], sealed[len(sealed)-gcm.Overhead():]
	b64 := base64.StdEncoding.EncodeToString
	return url.QueryEscape(b64(body) + "--" + b64(iv) + "--" + b64(tag)), nil
}

func openEnvelope(data []byte, purpose string) (json.RawMessage, error) {
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCookie, err)
	}
	if env.Rails.Pur != purpose {
		return nil, fmt.Errorf("%w: purpose %q", ErrInvalidCookie, env.Rails.Pur)
	}
	if env.Rails.Exp != nil {
		exp, err := time.Parse(time.RFC3339Nano, *env.Rails.Exp)
		if err != nil || time.Now().After(exp) {
			return nil, fmt.Errorf("%w: expired", ErrInvalidCookie)
		}
	}
	message, err := base64.StdEncoding.DecodeString(env.Rails.Message)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCookie, err)
	}
	return message, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("aes: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("gcm: %w", err)
	}
	return gcm, nil
}

func openGCM(key, iv, sealed []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("aes: %w", err)
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, len(iv))
	if err != nil {
		return nil, fmt.Errorf("gcm: %w", err)
	}
	return gcm.Open(nil, iv, sealed, nil)
}
