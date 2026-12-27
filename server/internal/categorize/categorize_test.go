package categorize

import (
	"errors"
	"testing"
)

func TestRubyFloat(t *testing.T) {
	for value, want := range map[float64]string{
		1: "1.0", 0.857: "0.857", 1e15: "1.0e+15", 999999999999999.9: "999999999999999.9",
		0.0001: "0.0001", 1e-05: "1.0e-05", -2.5: "-2.5",
	} {
		if got := rubyFloat(value); got != want {
			t.Errorf("rubyFloat(%v) = %q, want %q", value, got, want)
		}
	}
}

func TestRubyRound(t *testing.T) {
	for value, want := range map[float64]float64{0.8565: 0.857, 0.8575: 0.858, 0.9995: 1.0} {
		if got := rubyRound(value, 3); got != want {
			t.Errorf("rubyRound(%v, 3) = %v, want %v", value, got, want)
		}
	}
}

func TestDefaultSettingsDigest(t *testing.T) {
	settings, err := ParseBayesSettings([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.Digest(); got != "4f53cda18c2b" {
		t.Errorf("digest = %q", got)
	}
}

func TestASJSONEscapes(t *testing.T) {
	got := string(asJSON([]member{{"a", "<b> & \"c\"\n\u2028é"}, {"n", nil}}))
	want := `{"a":"\u003cb\u003e \u0026 \"c\"\n` + "\u2028é" + `","n":null}`
	if got != want {
		t.Errorf("asJSON = %s, want %s", got, want)
	}
}

func TestDecryptSetting(t *testing.T) {
	cipher := "JzKReP3C7KsMbPywkuTmYMg856kYHXM=--ysR2HNd2Ug8pFiQu--V9rLgJ+SUsURBqTrt3Xihg=="
	got, err := decryptSetting(cipher, "spike-only-not-secret")
	if err != nil || got != "sk-fake-harness-token" {
		t.Fatalf("decrypt = %q, %v", got, err)
	}
	if got, _ := decryptSetting(cipher, "another-secret"); got != cipher {
		t.Errorf("a value another key encrypted reads as stored, got %q", got)
	}
	if got, _ := decryptSetting("sk-plain", "spike-only-not-secret"); got != "sk-plain" {
		t.Errorf("plaintext reads as stored, got %q", got)
	}
	if _, err := decryptSetting(cipher, ""); err == nil {
		t.Error("no SECRET_KEY_BASE should fail")
	}
	encrypted, err := EncryptSetting("sk-new: \"key\"", "spike-only-not-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decryptSetting(encrypted, "spike-only-not-secret"); err != nil || got != "sk-new: \"key\"" {
		t.Errorf("round trip = %q, %v", got, err)
	}
}

func TestChatURL(t *testing.T) {
	for base, want := range map[string]string{
		"":                             "https://api.openai.com/v1/chat/completions",
		"http://fake:1/rails":          "http://fake:1/rails/v1/chat/completions",
		"http://fake:1/rails/":         "http://fake:1/rails/v1/chat/completions",
		"https://openrouter.ai/api/v1": "https://openrouter.ai/api/v1/chat/completions",
		"http://x/v1/":                 "http://x/v1/chat/completions",
	} {
		if got := chatURL(base); got != want {
			t.Errorf("chatURL(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestPositiveInteger(t *testing.T) {
	for text, want := range map[string]int64{"5": 5, " 08 ": 8, "1_000": 1000, "+3": 3, "0": 0, "-1": 0, "5abc": 0, "0x10": 0, "": 0} {
		got, _ := positiveInteger(text)
		if got != want {
			t.Errorf("positiveInteger(%q) = %d, want %d", text, got, want)
		}
	}
}

func TestParseAnswer(t *testing.T) {
	answer, err := parseAnswer("<think>{\"x\": 1}</think>Here:\n```json\n{\"categorizations\": [] /* none */}\n```")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := answer.get("categorizations"); !ok {
		t.Errorf("answer = %v", answer)
	}
	var failure *ProviderError
	if _, err := parseAnswer("no JSON"); !errors.As(err, &failure) || failure.Class != JSONErrorClass {
		t.Errorf("no JSON: %v", err)
	}
}

func TestChatContentErrors(t *testing.T) {
	cases := []struct {
		res   response
		class string
		msg   string
	}{
		{response{status: 401, contentType: "application/json", text: `{"error":{"message":"bad key"}}`}, ErrorClass, "401: bad key"},
		{response{status: 429, contentType: "application/json", text: `{"error":{"message":"slow down"}}`}, RetryableErrorClass, "429: slow down"},
		{response{status: 429, contentType: "application/json", text: `{"error":{"message":"insufficient_quota"}}`}, ErrorClass, "429: insufficient_quota"},
		{response{status: 400, contentType: "application/json", text: `{}`, url: "http://x/v1/chat/completions"}, JSONErrorClass,
			"400: the server responded with status 400 for POST http://x/v1/chat/completions"},
		{response{status: 503, contentType: "text/plain", text: "down", url: "http://x"}, RetryableErrorClass,
			"503: the server responded with status 503 for POST http://x"},
		{response{status: 200, contentType: "text/plain", text: "hello"}, ErrorClass, "the server's answer isn't a chat completion"},
	}
	for _, c := range cases {
		_, err := chatContent(&c.res)
		var failure *ProviderError
		if !errors.As(err, &failure) || failure.Class != c.class || failure.Message != c.msg {
			t.Errorf("%d %s: %v", c.res.status, c.res.text, err)
		}
	}
	content, err := chatContent(&response{status: 200, contentType: "application/json; charset=utf-8",
		text: `{"choices":[{"message":{"content":"{\"categorizations\":[]}"}}]}`})
	if err != nil || content != `{"categorizations":[]}` {
		t.Errorf("content = %q, %v", content, err)
	}
}

func TestDecisionsFrom(t *testing.T) {
	categories := []category{{id: "c1", name: "Food & Drink"}, {id: "c2", name: "Transport"}}
	answer, err := parseRubyJSON(`{"categorizations": [
		{"transaction_id": "t1", "category_name": "food and drink"},
		{"transaction_id": "t2", "category_name": "Gambling"},
		"odd", {"transaction_id": "t1", "category_name": "Transport"},
		{"transaction_id": "t3", "category_name": null}]}`)
	if err != nil {
		t.Fatal(err)
	}
	got := decisionsFrom(answer.(orderedObject), categories)
	if len(got) != 1 || got[0] != (decision{"t1", "c2"}) {
		t.Errorf("decisions = %v", got)
	}
}
