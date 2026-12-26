package syncs

import "testing"

// The expected keys are Ruby's, from the Rails container:
// Digest::MD5.hexdigest("sync:Account:<id>").to_i(16) % 2**62 and
// Digest::SHA1.hexdigest("auto_match_transfers:<id>").to_i(16) % 2**63.
func TestLockKeysMatchRails(t *testing.T) {
	if got := ExecutionLockKey("Account", "720db67d-edd7-5941-9160-d7f03e14fdac"); got != 2336938886183282190 {
		t.Errorf("execution lock key = %d", got)
	}
	if got := autoMatchLockKey("0b631e3a-088a-52b3-a227-d61eba1c12fd"); got != 4270138701058165667 {
		t.Errorf("auto-match lock key = %d", got)
	}
}

func TestExchangeRateToleranceFromEnv(t *testing.T) {
	cases := map[string]float64{
		"":         0.1,
		"abc":      0.1,
		"-0.2":     0.1,
		"Infinity": 0.1,
		"NaN":      0.1,
		"0.05":     0.05,
		" 0.2 ":    0.2,
		"0":        0,
		"0.9":      0.5,
	}
	for value, want := range cases {
		if got := ExchangeRateToleranceFromEnv(value); got != want {
			t.Errorf("ExchangeRateToleranceFromEnv(%q) = %v, want %v", value, got, want)
		}
	}
}
