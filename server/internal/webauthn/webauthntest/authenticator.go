// Package webauthntest is a software authenticator: it builds the
// credential a browser sends after navigator.credentials.create() with
// attestation "none", for a given challenge. Keys come from a seed, so the
// same spec gives the same credential id and public key every time (the
// write-compare harness needs Rails and Go to store the same values).
// "none" attestation carries no signature, so nothing is signed.
package webauthntest

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
)

// Spec describes the credential. The zero value is a valid ES256 passkey
// for the Rails default relying party (localhost, http://localhost:3000).
type Spec struct {
	// Seed makes the keys and the credential id; empty means "passkey".
	Seed string `yaml:"seed" json:"seed"`
	// Key is es256 (default), rs256, ps256, eddsa or es384. Alg overrides
	// the COSE algorithm label; NoAlg leaves it out.
	Key   string `yaml:"key" json:"key"`
	Alg   *int64 `yaml:"alg" json:"alg"`
	NoAlg bool   `yaml:"no_alg" json:"no_alg"`
	// Origin, RPID and Type of the client data; Challenge replaces the
	// challenge given to Build.
	Origin    string `yaml:"origin" json:"origin"`
	RPID      string `yaml:"rp_id" json:"rp_id"`
	Type      string `yaml:"type" json:"type"`
	Challenge string `yaml:"challenge" json:"challenge"`
	// Flags are left out of the default UP, UV (and AT) flags with
	// NoUserPresent, NoUserVerified; BackupState sets BS without BE.
	NoUserPresent  bool `yaml:"no_user_present" json:"no_user_present"`
	NoUserVerified bool `yaml:"no_user_verified" json:"no_user_verified"`
	NoAttestedData bool `yaml:"no_attested_data" json:"no_attested_data"`
	BackupState    bool `yaml:"backup_state" json:"backup_state"`
	BackupEligible bool `yaml:"backup_eligible" json:"backup_eligible"`
	// CredentialID is the raw id as base64url; empty derives 32 bytes from
	// the seed. ID replaces the "id" field only.
	CredentialID string  `yaml:"credential_id" json:"credential_id"`
	ID           *string `yaml:"id" json:"id"`
	SignCount    uint32  `yaml:"sign_count" json:"sign_count"`
	// Format is the attestation format ("none" by default) and AttStmt its
	// statement (empty by default), such as a packed one with a junk sig.
	Format  string         `yaml:"fmt" json:"fmt"`
	AttStmt map[string]any `yaml:"att_stmt" json:"att_stmt"`
	// Transports go into response.transports as they are (a list, a
	// string, anything); nil sends ["internal", "hybrid"].
	Transports any `yaml:"transports" json:"transports"`
	// TrailingBytes are appended to the authenticator data.
	TrailingBytes string `yaml:"trailing_bytes_hex" json:"trailing_bytes_hex"`
	// AttestationObject replaces the attestation object (base64url).
	AttestationObject string `yaml:"attestation_object" json:"attestation_object"`
}

const (
	flagUP = 0x01
	flagUV = 0x04
	flagBE = 0x08
	flagBS = 0x10
	flagAT = 0x40
)

// Build returns the PublicKeyCredential JSON (as toJSON() gives it) for
// the base64url challenge.
func Build(spec Spec, challenge string) (map[string]any, error) {
	if spec.Challenge != "" {
		challenge = spec.Challenge
	}
	clientData, err := json.Marshal(map[string]any{
		"type":        orDefault(spec.Type, "webauthn.create"),
		"challenge":   challenge,
		"origin":      orDefault(spec.Origin, "http://localhost:3000"),
		"crossOrigin": false,
	})
	if err != nil {
		return nil, fmt.Errorf("client data: %w", err)
	}
	rawID, err := spec.rawID()
	if err != nil {
		return nil, err
	}
	attestation := spec.AttestationObject
	if attestation == "" {
		object, err := spec.attestationObject(rawID)
		if err != nil {
			return nil, err
		}
		attestation = encode(object)
	}
	id := encode(rawID)
	if spec.ID != nil {
		id = *spec.ID
	}
	transports := spec.Transports
	if transports == nil {
		transports = []any{"internal", "hybrid"}
	}
	return map[string]any{
		"type":                    "public-key",
		"id":                      id,
		"rawId":                   encode(rawID),
		"authenticatorAttachment": "platform",
		"clientExtensionResults":  map[string]any{},
		"response": map[string]any{
			"clientDataJSON":    encode(clientData),
			"attestationObject": attestation,
			"transports":        transports,
		},
	}, nil
}

func (s Spec) seed() string { return orDefault(s.Seed, "passkey") }

func (s Spec) rawID() ([]byte, error) {
	if s.CredentialID != "" {
		id, err := base64.RawURLEncoding.DecodeString(s.CredentialID)
		if err != nil {
			return nil, fmt.Errorf("credential_id: %w", err)
		}
		return id, nil
	}
	sum := sha256.Sum256([]byte("credential id " + s.seed()))
	return sum[:], nil
}

func (s Spec) attestationObject(rawID []byte) ([]byte, error) {
	authData, err := s.authenticatorData(rawID)
	if err != nil {
		return nil, err
	}
	statement := s.AttStmt
	if statement == nil {
		statement = map[string]any{}
	}
	return Encode(Map{
		{"fmt", orDefault(s.Format, "none")},
		{"attStmt", statement},
		{"authData", authData},
	})
}

func (s Spec) authenticatorData(rawID []byte) ([]byte, error) {
	rpIDHash := sha256.Sum256([]byte(orDefault(s.RPID, "localhost")))
	flags := byte(flagUP | flagUV | flagAT)
	if s.NoUserPresent {
		flags &^= flagUP
	}
	if s.NoUserVerified {
		flags &^= flagUV
	}
	if s.NoAttestedData {
		flags &^= flagAT
	}
	if s.BackupState {
		flags |= flagBS
	}
	if s.BackupEligible {
		flags |= flagBE
	}
	data := append([]byte{}, rpIDHash[:]...)
	data = append(data, flags)
	data = binary.BigEndian.AppendUint32(data, s.SignCount)
	if !s.NoAttestedData {
		key, err := s.coseKey()
		if err != nil {
			return nil, err
		}
		data = append(data, make([]byte, 16)...)
		data = binary.BigEndian.AppendUint16(data, uint16(len(rawID)))
		data = append(data, rawID...)
		data = append(data, key...)
	}
	if s.TrailingBytes != "" {
		var extra []byte
		if _, err := fmt.Sscanf(s.TrailingBytes, "%x", &extra); err != nil {
			return nil, fmt.Errorf("trailing_bytes_hex: %w", err)
		}
		data = append(data, extra...)
	}
	return data, nil
}

// coseKey is the credential public key as a COSE_Key map.
func (s Spec) coseKey() ([]byte, error) {
	seed := sha512.Sum512([]byte("key " + s.seed()))
	var key Map
	var alg int64
	switch orDefault(s.Key, "es256") {
	case "es256":
		x, y, err := ecPoint(ecdh.P256(), seed[:32])
		if err != nil {
			return nil, err
		}
		key, alg = Map{{int64(1), int64(2)}, {int64(-1), int64(1)}, {int64(-2), x}, {int64(-3), y}}, -7
	case "es384":
		x, y, err := ecPoint(ecdh.P384(), seed[:48])
		if err != nil {
			return nil, err
		}
		key, alg = Map{{int64(1), int64(2)}, {int64(-1), int64(2)}, {int64(-2), x}, {int64(-3), y}}, -35
	case "rs256", "ps256":
		key, alg = Map{{int64(1), int64(3)}, {int64(-1), rsaModulus(s.seed())}, {int64(-2), []byte{1, 0, 1}}}, -257
		if s.Key == "ps256" {
			alg = -37
		}
	case "eddsa":
		public := ed25519.NewKeyFromSeed(seed[:32]).Public().(ed25519.PublicKey)
		key, alg = Map{{int64(1), int64(1)}, {int64(-1), int64(6)}, {int64(-2), []byte(public)}}, -8
	default:
		return nil, fmt.Errorf("unknown key type %q", s.Key)
	}
	if s.Alg != nil {
		alg = *s.Alg
	}
	if !s.NoAlg {
		key = append(Map{key[0], {int64(3), alg}}, key[1:]...)
	}
	return Encode(key)
}

func ecPoint(curve ecdh.Curve, scalar []byte) (x, y []byte, err error) {
	private, err := curve.NewPrivateKey(scalar)
	if err != nil {
		return nil, nil, fmt.Errorf("ec key: %w", err)
	}
	point := private.PublicKey().Bytes()
	size := (len(point) - 1) / 2
	return point[1 : 1+size], point[1+size:], nil
}

// rsaModulus is 256 bytes from the seed shaped like a 2048-bit modulus.
// Registration stores the key without using it, so it need not be one.
func rsaModulus(seed string) []byte {
	modulus := new(big.Int)
	for i := 0; modulus.BitLen() < 2048; i++ {
		block := sha512.Sum512([]byte(fmt.Sprintf("modulus %d %s", i, seed)))
		modulus.Lsh(modulus, 512).Or(modulus, new(big.Int).SetBytes(block[:]))
	}
	bytes := modulus.Bytes()[:256]
	bytes[0] |= 0x80
	bytes[255] |= 1
	return bytes
}

func encode(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
