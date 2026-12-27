package webauthn

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"slices"
)

// ErrInvalidAssertion is a passkey sign-in that must be refused.
var ErrInvalidAssertion = errors.New("invalid passkey assertion")

const (
	coseEC2X    = -2
	coseEC2Y    = -3
	coseCurve   = -1
	curveP256   = 1
	coseRSAN    = -1
	coseRSAE    = -2
	algES256    = -7
	algPS256    = -37
	algRS256    = -257
	minRSABits  = 2048
	p256Integer = 32
)

// Assertion is a passkey sign-in as the browser sent it, not yet verified.
type Assertion struct {
	// CredentialID and UserHandle are base64url without padding, as they
	// are stored.
	CredentialID string
	UserHandle   string

	authData   []byte
	clientJSON []byte
	signature  []byte
}

// ParseAssertion reads a PublicKeyCredential's toJSON().
func ParseAssertion(credential any) (Assertion, error) {
	payload, _ := credential.(map[string]any)
	response, _ := payload["response"].(map[string]any)
	if payload["type"] != "public-key" || response == nil {
		return Assertion{}, fmt.Errorf("%w: not a public key credential", ErrInvalidAssertion)
	}
	var id, rawID, userHandle []byte
	var assertion Assertion
	fields := []struct {
		name  string
		value any
		into  *[]byte
	}{
		{"id", payload["id"], &id},
		{"rawId", payload["rawId"], &rawID},
		{"userHandle", response["userHandle"], &userHandle},
		{"authenticatorData", response["authenticatorData"], &assertion.authData},
		{"clientDataJSON", response["clientDataJSON"], &assertion.clientJSON},
		{"signature", response["signature"], &assertion.signature},
	}
	for _, field := range fields {
		text, _ := field.value.(string)
		decoded, err := DecodeBase64URL(text)
		if err != nil || len(decoded) == 0 {
			return Assertion{}, fmt.Errorf("%w: %s", ErrInvalidAssertion, field.name)
		}
		*field.into = decoded
	}
	if !bytes.Equal(id, rawID) {
		return Assertion{}, fmt.Errorf("%w: id differs from rawId", ErrInvalidAssertion)
	}
	assertion.CredentialID, assertion.UserHandle = EncodeBase64URL(id), EncodeBase64URL(userHandle)
	return assertion, nil
}

// VerifyAssertion checks the assertion against the challenge it was asked
// for and the stored passkey, with the user present and verified. It
// returns the sign count to store.
func (rp RelyingParty) VerifyAssertion(assertion Assertion, challenge, publicKey string, signCount uint32) (uint32, error) {
	if err := rp.verifyAssertionClientData(assertion.clientJSON, challenge); err != nil {
		return 0, err
	}
	if len(assertion.authData) < authDataBaseLength {
		return 0, fmt.Errorf("%w: short authenticator data", ErrInvalidAssertion)
	}
	authData, outcome := parseAuthenticatorData(assertion.authData)
	if outcome != Verified {
		return 0, fmt.Errorf("%w: authenticator data", ErrInvalidAssertion)
	}
	rpIDHash := sha256.Sum256([]byte(rp.ID))
	if subtle.ConstantTimeCompare(authData.rpIDHash, rpIDHash[:]) != 1 {
		return 0, fmt.Errorf("%w: relying party", ErrInvalidAssertion)
	}
	if !authData.has(flagUserPresent) || !authData.has(flagUserVerified) {
		return 0, fmt.Errorf("%w: user not verified", ErrInvalidAssertion)
	}
	if authData.has(flagBackupState) && !authData.has(flagBackupEligible) {
		return 0, fmt.Errorf("%w: backup flags", ErrInvalidAssertion)
	}
	if err := verifySignature(assertion, publicKey); err != nil {
		return 0, err
	}
	if (authData.signCount != 0 || signCount != 0) && authData.signCount <= signCount {
		return 0, fmt.Errorf("%w: sign count did not increase", ErrInvalidAssertion)
	}
	return authData.signCount, nil
}

func (rp RelyingParty) verifyAssertionClientData(raw []byte, challenge string) error {
	data, ok := parseClientData(raw)
	if !ok || data["type"] != "webauthn.get" {
		return fmt.Errorf("%w: client data", ErrInvalidAssertion)
	}
	expected, err := DecodeBase64URL(challenge)
	if err != nil || len(expected) == 0 {
		return fmt.Errorf("%w: no challenge", ErrInvalidAssertion)
	}
	text, _ := data["challenge"].(string)
	sent, err := DecodeBase64URL(text)
	if err != nil || subtle.ConstantTimeCompare(sent, expected) != 1 {
		return fmt.Errorf("%w: challenge", ErrInvalidAssertion)
	}
	if origin, _ := data["origin"].(string); !slices.Contains(rp.AllowedOrigins, origin) {
		return fmt.Errorf("%w: origin", ErrInvalidAssertion)
	}
	return nil
}

func verifySignature(assertion Assertion, publicKey string) error {
	encoded, err := DecodeBase64URL(publicKey)
	if err != nil {
		return fmt.Errorf("stored passkey key: %w", err)
	}
	key, err := decodeCBOR(encoded)
	if err != nil {
		return fmt.Errorf("stored passkey key: %w", err)
	}
	clientHash := sha256.Sum256(assertion.clientJSON)
	digest := sha256.Sum256(slices.Concat(assertion.authData, clientHash[:]))
	algorithm, _ := key.lookupInt(coseALG)
	valid := false
	switch algorithm.number {
	case algES256:
		public, err := ecdsaKey(key)
		if err != nil {
			return err
		}
		valid = ecdsa.VerifyASN1(public, digest[:], assertion.signature)
	case algRS256, algPS256:
		public, err := rsaKey(key)
		if err != nil {
			return err
		}
		if algorithm.number == algRS256 {
			valid = rsa.VerifyPKCS1v15(public, crypto.SHA256, digest[:], assertion.signature) == nil
		} else {
			valid = rsa.VerifyPSS(public, crypto.SHA256, digest[:], assertion.signature, nil) == nil
		}
	default:
		return fmt.Errorf("stored passkey key: algorithm %d", algorithm.number)
	}
	if !valid {
		return fmt.Errorf("%w: signature", ErrInvalidAssertion)
	}
	return nil
}

func ecdsaKey(key cborItem) (*ecdsa.PublicKey, error) {
	curve, _ := key.lookupInt(coseCurve)
	x, _ := key.lookupInt(coseEC2X)
	y, _ := key.lookupInt(coseEC2Y)
	if curve.number != curveP256 || len(x.data) != p256Integer || len(y.data) != p256Integer {
		return nil, errors.New("stored passkey key: not a P-256 key")
	}
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), slices.Concat([]byte{4}, x.data, y.data))
	if err != nil {
		return nil, fmt.Errorf("stored passkey key: %w", err)
	}
	return public, nil
}

func rsaKey(key cborItem) (*rsa.PublicKey, error) {
	n, _ := key.lookupInt(coseRSAN)
	e, _ := key.lookupInt(coseRSAE)
	modulus, exponent := new(big.Int).SetBytes(n.data), new(big.Int).SetBytes(e.data)
	if modulus.BitLen() < minRSABits || !exponent.IsInt64() || exponent.Int64() < 3 || exponent.BitLen() > 31 {
		return nil, errors.New("stored passkey key: not a usable RSA key")
	}
	return &rsa.PublicKey{N: modulus, E: int(exponent.Int64())}, nil
}
