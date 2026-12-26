package categorize

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	asciiWord   = regexp.MustCompile(`[a-z0-9]+`)
	unicodeWord = regexp.MustCompile(`[\p{L}\p{N}]+`)
	// Family::BayesCategorizer::KEEP_SYMBOLS; Ruby's \s is ASCII whitespace.
	symbolWord = regexp.MustCompile(`[\p{L}\p{N}]+(?:[^\p{L}\p{N} \t\n\v\f\r][\p{L}\p{N}]+)*`)
)

func hasLetter(s string) bool {
	return strings.IndexFunc(s, unicode.IsLetter) >= 0
}

func allNumbers(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsNumber(r) }) < 0
}

// isCode is Family::BayesCategorizer::CODE: letters mixed with two or more
// digits, such as a reference "2k4l19".
func isCode(s string) bool {
	if !hasLetter(s) {
		return false
	}
	numbers := 0
	for _, r := range s {
		if unicode.IsNumber(r) {
			numbers++
		}
	}
	return numbers >= 2
}

// wordTokens is BayesCategorizer#word_tokens.
func wordTokens(settings BayesSettings, t *transaction) []string {
	parts := []string{t.entry.name}
	if settings.IncludeNotes && t.entry.notes != nil {
		parts = append(parts, *t.entry.notes)
	}
	if settings.MerchantNameWords && t.merchantName != nil {
		parts = append(parts, *t.merchantName)
	}
	text := rubyDowncase(strings.Join(parts, " "))
	var tokens []string
	switch settings.WordSplit {
	case "symbols":
		tokens = symbolWord.FindAllString(text, -1)
	case "unicode":
		tokens = unicodeWord.FindAllString(text, -1)
	default:
		tokens = asciiWord.FindAllString(text, -1)
	}
	if settings.DropNumbers {
		tokens = rejectTokens(tokens, func(token string) bool {
			if settings.WordSplit == "symbols" {
				return !hasLetter(token)
			}
			return allNumbers(token)
		})
	}
	if !settings.KeepSingleChars {
		tokens = rejectTokens(tokens, func(token string) bool { return utf8.RuneCountInString(token) < 2 })
	}
	if settings.DropCodes {
		tokens = rejectTokens(tokens, isCode)
	}
	if settings.Bigrams && len(tokens) > 1 {
		pairs := make([]string, 0, len(tokens)-1)
		for i := 0; i+1 < len(tokens); i++ {
			pairs = append(pairs, tokens[i]+" "+tokens[i+1])
		}
		tokens = append(tokens, pairs...)
	}
	return tokens
}

func rejectTokens(tokens []string, reject func(string) bool) []string {
	kept := []string{}
	for _, token := range tokens {
		if !reject(token) {
			kept = append(kept, token)
		}
	}
	return kept
}

// tally counts in first-seen order, as Enumerable#tally.
type tally struct {
	keys   []string
	counts map[string]int
}

func newTally() *tally { return &tally{counts: map[string]int{}} }

func (t *tally) add(key string, n int) {
	if _, ok := t.counts[key]; !ok {
		t.keys = append(t.keys, key)
	}
	t.counts[key] += n
}
