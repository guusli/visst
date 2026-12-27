package webauthntest

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
)

// BuildAssertion signs a passkey sign-in with the ES256 key Build makes for
// the same seed. userHandle is the user's id as base64url.
func BuildAssertion(spec Spec, challenge, userHandle string) (map[string]any, error) {
	clientData, err := json.Marshal(map[string]any{
		"type":      orDefault(spec.Type, "webauthn.get"),
		"challenge": challenge,
		"origin":    orDefault(spec.Origin, "http://localhost:3000"),
	})
	if err != nil {
		return nil, fmt.Errorf("client data: %w", err)
	}
	rawID, err := spec.rawID()
	if err != nil {
		return nil, err
	}
	authData := spec.assertionAuthData()
	signature, err := spec.sign(authData, clientData)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"type": "public-key", "id": encode(rawID), "rawId": encode(rawID),
		"response": map[string]any{
			"clientDataJSON": encode(clientData), "authenticatorData": encode(authData),
			"signature": encode(signature), "userHandle": userHandle,
		},
	}, nil
}

func (s Spec) assertionAuthData() []byte {
	rpIDHash := sha256.Sum256([]byte(orDefault(s.RPID, "localhost")))
	flags := byte(flagUP | flagUV)
	if s.NoUserPresent {
		flags &^= flagUP
	}
	if s.NoUserVerified {
		flags &^= flagUV
	}
	return binary.BigEndian.AppendUint32(append(slices.Clone(rpIDHash[:]), flags), s.SignCount)
}

func (s Spec) sign(authData, clientData []byte) ([]byte, error) {
	seed := sha512.Sum512([]byte("key " + s.seed()))
	if _, err := ecdh.P256().NewPrivateKey(seed[:32]); err != nil {
		return nil, fmt.Errorf("ec key: %w", err)
	}
	private, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), seed[:32])
	if err != nil {
		return nil, fmt.Errorf("ec key: %w", err)
	}
	clientHash := sha256.Sum256(clientData)
	digest := sha256.Sum256(slices.Concat(authData, clientHash[:]))
	return ecdsa.SignASN1(rand.Reader, private, digest[:])
}
