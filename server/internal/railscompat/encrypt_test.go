package railscompat

import (
	"strings"
	"testing"
)

func testDecryptor(t *testing.T) *Decryptor {
	t.Helper()
	decryptor, err := NewDecryptor(DerivedEncryptionKeys(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	return decryptor
}

// Produced by Rails: Invitation.type_for_attribute(:email).serialize(...).
func TestEncryptDeterministicMatchesRails(t *testing.T) {
	decryptor := testDecryptor(t)
	cases := map[string]string{
		"abc@example.com":       `{"p":"HcQC/h3LIEv8R0bc//XG","h":{"iv":"l6u99jJUtvM+91bg","at":"YFZQKCgPb2o225/9cZrzJg=="}}`,
		strings.Repeat("a", 64): `{"p":"lLqnZMANR1qUNTs0FPKv+AB5C022bCdF3l8ey0EmMcvcMiFmaiqNoa5i2l6xZEs0S+9WxQm1CCB7jzE1Fq50uw==","h":{"iv":"FxkjvG2Zl0Jni6M+","at":"ltCusaWP9RA84Kk3rlKAJw=="}}`,
	}
	for plain, want := range cases {
		got, err := decryptor.Encrypt(plain, true)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("Encrypt(%q):\n got %s\nwant %s", plain, got, want)
		}
	}
}

func TestEncryptRandomReadsBack(t *testing.T) {
	decryptor := testDecryptor(t)
	for _, plain := range []string{"Bob", "", strings.Repeat("long name ", 30)} {
		encrypted, err := decryptor.Encrypt(plain, false)
		if err != nil {
			t.Fatal(err)
		}
		got, deterministic, err := decryptor.DecryptMode(encrypted)
		if err != nil {
			t.Fatal(err)
		}
		if got != plain || deterministic {
			t.Errorf("round trip of %q gave %q (deterministic %v)", plain, got, deterministic)
		}
	}
}

func TestEncryptLongDeterministicIsStable(t *testing.T) {
	decryptor := testDecryptor(t)
	plain := strings.Repeat("a private key ", 100)
	first, err := decryptor.Encrypt(plain, true)
	if err != nil {
		t.Fatal(err)
	}
	second, err := decryptor.Encrypt(plain, true)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Error("equal values gave different ciphertexts")
	}
	got, deterministic, err := decryptor.DecryptMode(first)
	if err != nil || got != plain || !deterministic {
		t.Errorf("round trip failed: deterministic %v, err %v", deterministic, err)
	}
}

func TestEncryptBinaryNamesTheEncodingAsRails(t *testing.T) {
	decryptor := testDecryptor(t)
	for _, plain := range []string{"203.0.113.7", strings.Repeat("Mozilla/5.0 ", 20)} {
		encrypted, err := decryptor.EncryptBinary(plain)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(encrypted, `"at":`) || !strings.Contains(encrypted, `,"e":"QVNDSUktOEJJVA=="`) {
			t.Errorf("headers of %s", encrypted)
		}
		if len(plain) > compressionThreshold && !strings.HasSuffix(encrypted, `"e":"QVNDSUktOEJJVA==","c":true}}`) {
			t.Errorf("compressed headers out of Rails' order: %s", encrypted)
		}
		got, deterministic, encoding, err := decryptor.DecryptDetails(encrypted)
		if err != nil {
			t.Fatal(err)
		}
		if got != plain || deterministic || encoding != BinaryEncoding {
			t.Errorf("round trip of %q gave %q (deterministic %v, encoding %q)", plain, got, deterministic, encoding)
		}
	}
}
