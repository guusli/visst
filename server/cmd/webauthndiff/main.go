// Command webauthndiff checks internal/webauthn against the webauthn gem.
// It prints one JSON line per credential (valid ones from the software
// authenticator, hand-made edge cases and 20,000 random corruptions of an
// attestation object) with Go's verdict; writecompare/webauthn_diff.rb
// runs each through the gem inside the Rails container and reports every
// case where Go says verified or failed and Ruby does otherwise:
//
//	go run ./cmd/webauthndiff > /tmp/diff.jsonl
//	docker cp writecompare/webauthn_diff.rb visst-wc-rails:/tmp/
//	docker exec -i visst-wc-rails ./bin/rails runner /tmp/webauthn_diff.rb < /tmp/diff.jsonl
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"

	"github.com/guusli/visst/server/internal/webauthn"
	"github.com/guusli/visst/server/internal/webauthn/webauthntest"
)

type row struct {
	Name       string `json:"name"`
	Credential any    `json:"credential"`
	Challenge  any    `json:"challenge"`
	Outcome    string `json:"outcome"`
	ID         string `json:"id,omitempty"`
	PublicKey  string `json:"public_key,omitempty"`
	SignCount  uint32 `json:"sign_count"`
}

var rp = webauthn.RelyingParty{ID: "localhost", AllowedOrigins: []string{"http://localhost:3000"}}

func i64(v int64) *int64   { return &v }
func str(v string) *string { return &v }

func main() {
	challenge := base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	out := json.NewEncoder(os.Stdout)
	emit := func(name string, credential any, ch any) {
		// round trip through JSON so numbers are json.Number as in params
		raw, _ := json.Marshal(credential)
		var parsed any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&parsed); err != nil {
			panic(err)
		}
		reg, outcome := rp.VerifyRegistration(parsed, ch)
		r := row{Name: name, Credential: credential, Challenge: ch, Outcome: []string{"verified", "failed", "unsure"}[outcome]}
		if outcome == webauthn.Verified {
			r.ID, r.PublicKey, r.SignCount = reg.CredentialID, reg.PublicKey, reg.SignCount
		}
		out.Encode(r)
	}
	specs := map[string]webauthntest.Spec{
		"es256": {}, "rs256": {Key: "rs256"}, "ps256": {Key: "ps256"}, "eddsa": {Key: "eddsa"}, "es384": {Key: "es384"},
		"wrong origin": {Origin: "http://evil.example"}, "wrong rp": {RPID: "evil.example"}, "wrong type": {Type: "webauthn.get"},
		"wrong challenge": {Challenge: "AAAA"}, "bad challenge b64": {Challenge: "A"}, "no uv": {NoUserVerified: true},
		"no up": {NoUserPresent: true}, "no up no uv": {NoUserPresent: true, NoUserVerified: true}, "no at": {NoAttestedData: true},
		"bs without be": {BackupState: true}, "bs be": {BackupState: true, BackupEligible: true}, "be": {BackupEligible: true},
		"packed junk": {Format: "packed", AttStmt: map[string]any{"alg": -7, "sig": "junk"}}, "unknown fmt": {Format: "foo"},
		"fmt tpm": {Format: "tpm"}, "alg -8": {Alg: i64(-8)}, "alg 999": {Alg: i64(999)}, "no alg": {NoAlg: true}, "alg -257 on ec": {Alg: i64(-257)},
		"sign count": {SignCount: 4294967295}, "trailing": {TrailingBytes: "00"}, "id mismatch": {ID: str("AAAA")},
		"id std b64": {CredentialID: "-_-_"}, "id padded": {ID: str(base64.URLEncoding.EncodeToString(mustB64("q83vEjRWeJA")))}, "id empty": {CredentialID: "", ID: str("")},
	}
	for name, spec := range specs {
		cred, err := webauthntest.Build(spec, challenge)
		if err != nil {
			fmt.Fprintln(os.Stderr, name, err)
			continue
		}
		emit(name, cred, challenge)
	}
	base, _ := webauthntest.Build(webauthntest.Spec{}, challenge)
	emit("blank challenge", base, "  ")
	emit("nil challenge", base, nil)
	emit("int challenge", base, 5)
	emit("bad session challenge", base, "A")
	mutate := func(name string, f func(c map[string]any)) {
		c, _ := webauthntest.Build(webauthntest.Spec{}, challenge)
		f(c)
		emit(name, c, challenge)
	}
	resp := func(c map[string]any) map[string]any { return c["response"].(map[string]any) }
	mutate("rawId int", func(c map[string]any) { c["rawId"] = 5 })
	mutate("rawId nil", func(c map[string]any) { delete(c, "rawId") })
	mutate("rawId bad", func(c map[string]any) { c["rawId"] = "A" })
	mutate("response nil", func(c map[string]any) { delete(c, "response") })
	mutate("response string", func(c map[string]any) { c["response"] = "x" })
	mutate("response array", func(c map[string]any) { c["response"] = []any{1} })
	mutate("att int", func(c map[string]any) { resp(c)["attestationObject"] = 1 })
	mutate("cdj nil", func(c map[string]any) { delete(resp(c), "clientDataJSON") })
	mutate("type nil", func(c map[string]any) { delete(c, "type") })
	mutate("type other", func(c map[string]any) { c["type"] = "x" })
	mutate("id nil", func(c map[string]any) { delete(c, "id") })
	mutate("id false", func(c map[string]any) { c["id"] = false })
	mutate("id true", func(c map[string]any) { c["id"] = true })
	mutate("id int", func(c map[string]any) { c["id"] = 3 })
	mutate("transports str", func(c map[string]any) { resp(c)["transports"] = "usb" })
	cdj := func(name, json string) {
		mutate(name, func(c map[string]any) { resp(c)["clientDataJSON"] = base64.RawURLEncoding.EncodeToString([]byte(json)) })
	}
	cdj("cd array", `[1]`)
	cdj("cd string", `"webauthn.create"`)
	cdj("cd null", `null`)
	cdj("cd invalid", `{`)
	cdj("cd dup", `{"type":"webauthn.get","type":"webauthn.create","challenge":"`+challenge+`","origin":"http://localhost:3000"}`)
	cdj("cd comment", `{"type":"webauthn.create",/*x*/"challenge":"`+challenge+`","origin":"http://localhost:3000"}`)
	cdj("cd challenge int", `{"type":"webauthn.create","challenge":5,"origin":"http://localhost:3000"}`)
	cdj("cd challenge bad", `{"type":"webauthn.create","challenge":"A","origin":"http://localhost:3000"}`)
	cdj("cd origin int", `{"type":"webauthn.create","challenge":"`+challenge+`","origin":1}`)
	cdj("cd type int", `{"type":1,"challenge":"`+challenge+`","origin":"http://localhost:3000"}`)
	cdj("cd ok", `{"type":"webauthn.create","challenge":"`+challenge+`","origin":"http://localhost:3000"}`)
	att := func(name string, object any) {
		bytes, err := webauthntest.Encode(object)
		if err != nil {
			panic(err)
		}
		mutate(name, func(c map[string]any) { resp(c)["attestationObject"] = base64.RawURLEncoding.EncodeToString(bytes) })
	}
	authData := baseAuthData()
	att("att array", []any{1})
	att("att no authData", webauthntest.Map{{"fmt", "none"}, {"attStmt", map[string]any{}}})
	att("att authData text", webauthntest.Map{{"fmt", "none"}, {"attStmt", map[string]any{}}, {"authData", "x"}})
	att("att short", webauthntest.Map{{"fmt", "none"}, {"attStmt", map[string]any{}}, {"authData", authData[:36]}})
	att("att 37", webauthntest.Map{{"fmt", "none"}, {"attStmt", map[string]any{}}, {"authData", authData[:37]}})
	att("att no fmt", webauthntest.Map{{"attStmt", map[string]any{}}, {"authData", authData}})
	att("att fmt int", webauthntest.Map{{"fmt", 1}, {"attStmt", map[string]any{}}, {"authData", authData}})
	att("att fmt bytes", webauthntest.Map{{"fmt", []byte("none")}, {"attStmt", map[string]any{}}, {"authData", authData}})
	att("att int key", webauthntest.Map{{"fmt", "none"}, {1, 1}, {"authData", authData}})
	// cose key variants
	cose := func(name string, key webauthntest.Map, extFlag bool, ext []byte) {
		ad := append([]byte{}, authData[:37]...)
		if extFlag {
			ad[32] |= 0x80
		}
		ad = append(ad, authData[37:37+16+2+32]...)
		encoded, _ := webauthntest.Encode(key)
		ad = append(ad, encoded...)
		ad = append(ad, ext...)
		att(name, webauthntest.Map{{"fmt", "none"}, {"attStmt", map[string]any{}}, {"authData", ad}})
	}
	x, y := make([]byte, 32), make([]byte, 32)
	x[0], y[0] = 1, 2
	ec := func(extra ...webauthntest.Pair) webauthntest.Map {
		return append(webauthntest.Map{{int64(1), int64(2)}, {int64(3), int64(-7)}, {int64(-1), int64(1)}, {int64(-2), x}, {int64(-3), y}}, extra...)
	}
	cose("cose ok", ec(), false, nil)
	cose("cose extra text key", ec(webauthntest.Pair{"foo", "bar"}), false, nil)
	cose("cose with d", ec(webauthntest.Pair{int64(-4), []byte{1}}), false, nil)
	cose("cose no y", webauthntest.Map{{int64(1), int64(2)}, {int64(3), int64(-7)}, {int64(-1), int64(1)}, {int64(-2), x}}, false, nil)
	cose("cose kty 4", webauthntest.Map{{int64(1), int64(4)}, {int64(3), int64(-7)}, {int64(-1), x}}, false, nil)
	cose("cose kty 9", webauthntest.Map{{int64(1), int64(9)}, {int64(3), int64(-7)}}, false, nil)
	cose("cose no kty", webauthntest.Map{{int64(3), int64(-7)}}, false, nil)
	cose("cose alg text", webauthntest.Map{{int64(1), int64(2)}, {int64(3), "ES256"}, {int64(-1), int64(1)}, {int64(-2), x}, {int64(-3), y}}, false, nil)
	cose("cose alg null", webauthntest.Map{{int64(1), int64(2)}, {int64(3), nil}, {int64(-1), int64(1)}, {int64(-2), x}, {int64(-3), y}}, false, nil)
	cose("cose alg false", webauthntest.Map{{int64(1), int64(2)}, {int64(3), false}, {int64(-1), int64(1)}, {int64(-2), x}, {int64(-3), y}}, false, nil)
	cose("cose rsa private partial", webauthntest.Map{{int64(1), int64(3)}, {int64(3), int64(-257)}, {int64(-1), x}, {int64(-2), y}, {int64(-3), y}}, false, nil)
	cose("cose x int", webauthntest.Map{{int64(1), int64(2)}, {int64(3), int64(-7)}, {int64(-1), int64(1)}, {int64(-2), int64(5)}, {int64(-3), y}}, false, nil)
	cose("cose array", nil, false, nil)
	cose("ext map", ec(), true, []byte{0xa1, 0x61, 0x61, 0x01})
	cose("ext null", ec(), true, []byte{0xf6})
	cose("ext false", ec(), true, []byte{0xf4})
	cose("ext empty", ec(), true, nil)
	cose("ext two items", ec(), true, []byte{0x01, 0x02})
	cose("cose nested", ec(webauthntest.Pair{int64(7), []any{webauthntest.Map{{"a", []any{true, nil}}}}}), false, nil)
	for n := 0; n <= 37+18+33; n++ {
		att(fmt.Sprintf("trunc %d", n), webauthntest.Map{{"fmt", "none"}, {"attStmt", map[string]any{}}, {"authData", authData[:n]}})
	}
	for _, idLen := range []int{0, 1, 31, 33, 200} {
		ad := append([]byte{}, authData[:37+16]...)
		ad = append(ad, byte(idLen>>8), byte(idLen))
		ad = append(ad, authData[37+18:]...)
		att(fmt.Sprintf("idlen %d", idLen), webauthntest.Map{{"fmt", "none"}, {"attStmt", map[string]any{}}, {"authData", ad}})
	}
	// random byte flips over authData and the whole object
	rng := rand.New(rand.NewSource(1))
	good, _ := webauthntest.Build(webauthntest.Spec{}, challenge)
	goodAtt, _ := base64.RawURLEncoding.DecodeString(good["response"].(map[string]any)["attestationObject"].(string))
	for i := 0; i < 20000; i++ {
		b := append([]byte{}, goodAtt...)
		for m := 0; m <= rng.Intn(3); m++ {
			if len(b) == 0 {
				break
			}
			switch rng.Intn(3) {
			case 0:
				b[rng.Intn(len(b))] = byte(rng.Intn(256))
			case 1:
				b = b[:rng.Intn(len(b))]
			default:
				p := rng.Intn(len(b))
				b = append(b[:p], append([]byte{byte(rng.Intn(256))}, b[p:]...)...)
			}
		}
		enc := base64.RawURLEncoding.EncodeToString(b)
		mutate(fmt.Sprintf("flip %d", i), func(c map[string]any) { resp(c)["attestationObject"] = enc })
	}
}

func mustB64(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }

func baseAuthData() []byte {
	c, _ := webauthntest.Build(webauthntest.Spec{}, "x")
	att, _ := base64.RawURLEncoding.DecodeString(c["response"].(map[string]any)["attestationObject"].(string))
	// authData is the last item: fmt, attStmt, authData; find by suffix length
	// encoded: a3 63 'fmt' 64 'none' 67 'attStmt' a0 68 'authData' 58 len ...
	idx := len(att)
	for i := 0; i+9 < len(att); i++ {
		if string(att[i:i+8]) == "authData" {
			idx = i + 8
			break
		}
	}
	head := att[idx]
	if head == 0x58 {
		return att[idx+2:]
	}
	return att[idx+3:]
}
