package api

import "testing"

func TestPasswordCheckReadsFirst72BytesAsBcryptGem(t *testing.T) {
	// BCrypt::Password.create("é" * 36, cost: 4) from the bcrypt gem 3.1.22.
	digest := "$2a$04$ryuOXFZwVQ7h6gIxlfs1jeK1RIYm0Ck3N3cU.f8pWSQwmbfVMAQem"
	long := ""
	for range 36 {
		long += "é"
	}
	for password, want := range map[string]bool{long: true, long + "more": true, long[:70]: false, "": false} {
		got, err := passwordCheck{password: password, digest: &digest}.matches()
		if err != nil || got != want {
			t.Errorf("%q: %v %v", password, got, err)
		}
	}
	if got, err := (passwordCheck{password: "x"}).matches(); got || err != nil {
		t.Errorf("no digest: %v %v", got, err)
	}
}

func TestPasskeyTransports(t *testing.T) {
	credential := map[string]any{"response": map[string]any{"transports": []any{"usb", "", " ", 5.0, "nfc", []any{"x"}}}}
	got, ok := passkeyTransports(credential)
	if !ok || len(got) != 2 || got[0] != "usb" || got[1] != "nfc" {
		t.Fatalf("%v %v", got, ok)
	}
	if _, ok := passkeyTransports(map[string]any{"response": map[string]any{"transports": map[string]any{}}}); ok {
		t.Fatal("an object of transports should go to Rails")
	}
}
