// Package webauthn verifies passkey registrations exactly as the webauthn
// gem (3.5) does for Api::V1::PasskeysController: a relying party with
// verify_attestation_statement: false, user presence and verification
// required, and the gem's default algorithms.
//
// Every step can end in three ways. Rails either accepts the credential,
// fails it with an error the controller rescues (a 422 with the same
// message whichever step failed), or raises something it does not rescue
// (a 500, and the session is not saved). Go only decides the first two; for
// anything it is not sure Ruby reads the same way, VerifyRegistration says
// Unsure and the request goes to Rails before Go changes anything.
package webauthn

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Outcome int

const (
	// Verified: Rails saves the credential.
	Verified Outcome = iota
	// Failed: Rails rescues the error and renders its failure message.
	Failed
	// Unsure: Rails may raise an error it does not rescue, or read the
	// input differently; leave the request to it.
	Unsure
)

// Registration is what the controller stores from a verified credential.
type Registration struct {
	// CredentialID is the credential's "id" as the client sent it.
	CredentialID string
	// PublicKey is the COSE key from the authenticator data, base64url
	// without padding.
	PublicKey string
	SignCount uint32
}

// RelyingParty is the WebAuthn::RelyingParty of WebauthnRelyingParty.
type RelyingParty struct {
	ID             string
	AllowedOrigins []string
}

const (
	maxCredentialIDLength = 1023
	authDataBaseLength    = 32 + 1 + 4
	aaguidLength          = 16
)

const (
	flagUserPresent       = 0x01
	flagUserVerified      = 0x04
	flagBackupEligible    = 0x08
	flagBackupState       = 0x10
	flagAttestedData      = 0x40
	flagExtensionIncluded = 0x80
)

const (
	coseKTY = 1
	coseALG = 3

	ktyOKP = 1
	ktyEC2 = 2
	ktyRSA = 3
)

// The attestation formats the gem knows. With verify_attestation_statement
// off it never looks at the statement, so any of these is accepted.
var attestationFormats = map[string]bool{
	"none": true, "fido-u2f": true, "packed": true, "android-safetynet": true,
	"android-key": true, "tpm": true, "apple": true,
}

// RelyingParty::DEFAULT_ALGORITHMS (ES256, PS256, RS256) by COSE id. Other
// algorithms the cose gem knows fail the same way as unknown ones.
var acceptedAlgorithms = map[int64]bool{-7: true, -37: true, -257: true}

var loneSurrogateEscape = regexp.MustCompile(`\\u[dD][89a-fA-F]`)

type registrationCheck struct {
	rp         RelyingParty
	credential map[string]any
	challenge  any
	rawID      []byte
	attestBlob []byte
	clientJSON []byte
}

// VerifyRegistration is
//
//	challenge = session.delete(:webauthn_registration_challenge)
//	return render_failure if challenge.blank?
//	relying_party.verify_registration(webauthn_credential_payload, challenge,
//	  user_presence: true, user_verification: true)
//
// for the challenge as the session holds it (nil when absent) and the
// credential param (nil when absent).
func (rp RelyingParty) VerifyRegistration(credential any, challenge any) (Registration, Outcome) {
	if rubyBlankValue(challenge) {
		return Registration{}, Failed
	}
	payload, ok := credential.(map[string]any)
	if !ok || len(payload) == 0 {
		return Registration{}, Unsure
	}
	check := &registrationCheck{rp: rp, credential: payload, challenge: challenge}
	if outcome := check.fromClient(); outcome != Verified {
		return Registration{}, outcome
	}
	return check.verify()
}

// fromClient is PublicKeyCredentialWithAttestation.from_client: the
// base64url fields decoded in the gem's order.
func (c *registrationCheck) fromClient() Outcome {
	var outcome Outcome
	if c.rawID, outcome = decodeField(c.credential["rawId"]); outcome != Verified {
		return outcome
	}
	var fields map[string]any
	switch response := c.credential["response"].(type) {
	case nil:
		return Failed
	case map[string]any:
		fields = response
	default:
		return Unsure
	}
	if c.attestBlob, outcome = decodeField(fields["attestationObject"]); outcome != Verified {
		return outcome
	}
	c.clientJSON, outcome = decodeField(fields["clientDataJSON"])
	return outcome
}

// decodeField is the relying party's encoder.decode on a value from the
// params: a string that is not base64 makes Ruby raise ArgumentError (not
// rescued), anything else NoMethodError (rescued).
func decodeField(value any) ([]byte, Outcome) {
	text, ok := value.(string)
	if !ok {
		return nil, Failed
	}
	decoded, err := DecodeBase64URL(text)
	if err != nil {
		return nil, Unsure
	}
	return decoded, Verified
}

func (c *registrationCheck) verify() (Registration, Outcome) {
	challenge, ok := c.challenge.(string)
	if !ok {
		return Registration{}, Failed
	}
	if outcome := c.verifyCredential(); outcome != Verified {
		return Registration{}, outcome
	}
	expected, err := DecodeBase64URL(challenge)
	if err != nil {
		return Registration{}, Unsure
	}
	if outcome := c.verifyClientData(expected); outcome != Verified {
		return Registration{}, outcome
	}
	return c.verifyAttestation()
}

// verifyCredential is PublicKeyCredential#verify after the challenge class
// check: a wrong type or id raises RuntimeError, which the controller does
// not rescue; an id that is not a string fails to decode (NoMethodError).
func (c *registrationCheck) verifyCredential() Outcome {
	if c.credential["type"] != "public-key" {
		return Unsure
	}
	switch id := c.credential["id"].(type) {
	case nil:
		return Unsure
	case bool:
		if !id {
			return Unsure
		}
		return Failed
	case string:
		decoded, err := DecodeBase64URL(id)
		if err != nil || !bytes.Equal(decoded, c.rawID) {
			return Unsure
		}
		return Verified
	default:
		return Failed
	}
}

// verifyClientData is the type, challenge and origin steps of
// AuthenticatorResponse#verify.
func (c *registrationCheck) verifyClientData(expectedChallenge []byte) Outcome {
	data, ok := parseClientData(c.clientJSON)
	if !ok {
		return Unsure
	}
	if data["type"] != "webauthn.create" {
		return Failed
	}
	challenge, outcome := decodeField(data["challenge"])
	if outcome != Verified {
		return outcome
	}
	if subtle.ConstantTimeCompare(challenge, expectedChallenge) != 1 {
		return Failed
	}
	origin, ok := data["origin"].(string)
	if !ok || !slices.Contains(c.rp.AllowedOrigins, origin) {
		return Failed
	}
	return Verified
}

// parseClientData is JSON.parse of clientDataJSON, when Go reads it as Ruby
// does: valid UTF-8, one object, no duplicate keys, no lone surrogates.
func parseClientData(raw []byte) (map[string]any, bool) {
	if !utf8.Valid(raw) || loneSurrogateEscape.Match(raw) || hasDuplicateTopLevelKey(raw) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var data map[string]any
	if err := decoder.Decode(&data); err != nil || data == nil {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return data, true
}

func hasDuplicateTopLevelKey(raw []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		key, _ := token.(string)
		if seen[key] {
			return true
		}
		seen[key] = true
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			return false
		}
	}
	return false
}

// authenticatorData is the parts of the gem's AuthenticatorData record the
// registration checks read.
type authenticatorData struct {
	rpIDHash     []byte
	flags        byte
	signCount    uint32
	credentialID []byte
	publicKey    []byte
	algorithm    cborItem
}

func (a authenticatorData) has(flag byte) bool { return a.flags&flag != 0 }

// verifyAttestation is the rest of AuthenticatorAttestationResponse#verify,
// in its order, from the authenticator data step on.
func (c *registrationCheck) verifyAttestation() (Registration, Outcome) {
	authData, outcome := c.authenticatorData()
	if outcome != Verified {
		return Registration{}, outcome
	}
	expectedHash := sha256.Sum256([]byte(c.rp.ID))
	switch {
	case !bytes.Equal(authData.rpIDHash, expectedHash[:]):
		return Registration{}, Failed
	case !authData.has(flagUserPresent) && !authData.has(flagUserVerified):
		return Registration{}, Failed
	case !authData.has(flagUserVerified):
		return Registration{}, Failed
	case !authData.has(flagBackupEligible) && authData.has(flagBackupState):
		return Registration{}, Failed
	case !authData.has(flagAttestedData):
		return Registration{}, Failed
	case authData.algorithm.kind != cborInt || !acceptedAlgorithms[authData.algorithm.number]:
		return Registration{}, Failed
	case len(authData.credentialID) > maxCredentialIDLength:
		return Registration{}, Failed
	}
	return Registration{
		CredentialID: c.credential["id"].(string),
		PublicKey:    EncodeBase64URL(authData.publicKey),
		SignCount:    authData.signCount,
	}, Verified
}

// authenticatorData parses the attestation object and runs
// AuthenticatorData#valid?.
func (c *registrationCheck) authenticatorData() (authenticatorData, Outcome) {
	object, err := decodeCBOR(c.attestBlob)
	if err != nil || object.kind != cborMap {
		return authenticatorData{}, Unsure
	}
	for _, key := range object.keys {
		if key.kind != cborText {
			return authenticatorData{}, Unsure
		}
	}
	raw, ok := object.lookupText("authData")
	if !ok || raw.kind != cborBytes {
		return authenticatorData{}, Unsure
	}
	if outcome := readableLength(len(raw.data), 32, authDataBaseLength); outcome != Verified {
		return authenticatorData{}, outcome
	}
	if outcome := attestationFormat(object); outcome != Verified {
		return authenticatorData{}, outcome
	}
	return parseAuthenticatorData(raw.data)
}

// attestationFormat is AttestationStatement.from: an unknown format raises
// FormatNotSupportedError, a WebAuthn::Error.
func attestationFormat(object cborItem) Outcome {
	format, ok := object.lookupText("fmt")
	switch {
	case !ok:
		return Failed
	case format.kind == cborText:
		if attestationFormats[string(format.data)] {
			return Verified
		}
		return Failed
	case format.kind == cborBytes:
		return Unsure
	}
	return Failed
}

func parseAuthenticatorData(data []byte) (authenticatorData, Outcome) {
	authData := authenticatorData{
		rpIDHash:  data[:32],
		flags:     data[32],
		signCount: binary.BigEndian.Uint32(data[33:37]),
	}
	rest := data[authDataBaseLength:]
	if authData.has(flagAttestedData) {
		var outcome Outcome
		rest, outcome = authData.readAttestedCredential(rest)
		if outcome != Verified {
			return authenticatorData{}, outcome
		}
	}
	if !authData.has(flagExtensionIncluded) {
		if len(rest) != 0 {
			return authenticatorData{}, Failed
		}
		return authData, Verified
	}
	extensions, err := decodeCBOR(rest)
	if err != nil {
		return authenticatorData{}, Unsure
	}
	if !extensions.truthy() {
		return authenticatorData{}, Failed
	}
	return authData, Verified
}

// readAttestedCredential is AttestedCredentialData: the credential id and
// the COSE key, whose end is where the cbor gem's encoding of the first
// item after the id ends. It returns the bytes after the key.
func (a *authenticatorData) readAttestedCredential(data []byte) ([]byte, Outcome) {
	if outcome := readableLength(len(data), aaguidLength, aaguidLength+2); outcome != Verified {
		return nil, outcome
	}
	idLength := int(binary.BigEndian.Uint16(data[aaguidLength:]))
	data = data[aaguidLength+2:]
	if outcome := readableLength(len(data), idLength, idLength); outcome != Verified {
		return nil, outcome
	}
	a.credentialID, data = data[:idLength], data[idLength:]
	if len(data) == 0 {
		return nil, Unsure
	}
	key, length, err := decodeCBORItem(data)
	if err != nil {
		return nil, Unsure
	}
	a.publicKey = data[:length]
	if outcome := checkCOSEKey(key); outcome != Verified {
		return nil, outcome
	}
	algorithm, ok := key.lookupInt(coseALG)
	if !ok || !algorithm.truthy() {
		return nil, Failed
	}
	if algorithm.kind != cborInt {
		return nil, Unsure
	}
	a.algorithm = algorithm
	return data[length:], Verified
}

// readableLength is how BinData fails on a record of length bytes whose
// first field is fixed bytes long: with nothing to read it raises EOFError
// (which the gem turns into a rescued format error), within the field
// IOError ("data truncated", not rescued), and after it EOFError again,
// since the remaining fields are read bit by bit.
func readableLength(available, fixed, length int) Outcome {
	switch {
	case available >= length:
		return Verified
	case available == 0 || available >= fixed:
		return Failed
	}
	return Unsure
}

// checkCOSEKey is COSE::Key.deserialize for the key types Go knows the cose
// gem's rules for; a missing required field raises ArgumentError there.
func checkCOSEKey(key cborItem) Outcome {
	if key.kind != cborMap {
		return Unsure
	}
	kty, ok := key.lookupInt(coseKTY)
	if !ok || kty.kind != cborInt {
		return Unsure
	}
	var required, absent []int64
	switch kty.number {
	case ktyEC2:
		required = []int64{-1, -2, -3}
	case ktyOKP:
		required = []int64{-1, -2}
	case ktyRSA:
		required = []int64{-1, -2}
		absent = []int64{-3, -4, -5, -6, -7, -8}
	default:
		return Unsure
	}
	for _, label := range required {
		if value, ok := key.lookupInt(label); !ok || !value.truthy() {
			return Unsure
		}
	}
	for _, label := range absent {
		if _, ok := key.lookupInt(label); ok {
			return Unsure
		}
	}
	return Verified
}

// DecodeBase64URL is the gem's Base64UrlEncoder.decode: padding added when
// missing, both alphabets taken, then strict Base64.
func DecodeBase64URL(data string) ([]byte, error) {
	if !strings.HasSuffix(data, "=") && len(data)%4 != 0 {
		data += strings.Repeat("=", 4-len(data)%4)
	}
	if strings.ContainsAny(data, "\r\n") {
		return nil, errors.New("invalid base64")
	}
	data = strings.NewReplacer("-", "+", "_", "/").Replace(data)
	return base64.StdEncoding.Strict().DecodeString(data)
}

// EncodeBase64URL is the gem's Base64UrlEncoder.encode: URL-safe, no
// padding.
func EncodeBase64URL(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

// rubyBlankValue is Object#blank? on a value from the session.
func rubyBlankValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return strings.TrimFunc(v, unicode.IsSpace) == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}
