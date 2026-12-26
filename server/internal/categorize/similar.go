package categorize

import (
	"math"
	"strings"
)

const (
	similarMinDocumentCap = 50
	similarGram           = 3
)

// weights is a feature vector in insertion order.
type weights struct {
	keys   []string
	values map[string]float64
}

type features struct {
	words, grams *tally
}

type vectors struct {
	words, grams weights
}

type posting struct {
	index  int
	weight float64
}

// similarMatcher is Family::SimilarMatcher over a pool of transactions with
// merchants.
type similarMatcher struct {
	pool          []*transaction
	threshold     float64
	minNeighbours int
	idfs          [2]map[string]float64
	index         [2]map[string][]posting
}

func newSimilarMatcher(pool []*transaction, threshold float64, minNeighbours int64, commonShare float64) *similarMatcher {
	m := &similarMatcher{pool: pool, threshold: threshold, minNeighbours: int(minNeighbours)}
	poolFeatures := make([]features, len(pool))
	for i, t := range pool {
		poolFeatures[i] = textFeatures(t.entry.name)
	}
	maxDocuments := max(int(math.Floor(float64(len(pool))*commonShare)), similarMinDocumentCap)
	for kind := range 2 {
		documents := newTally()
		for _, f := range poolFeatures {
			for _, feature := range f.kind(kind).keys {
				documents.add(feature, 1)
			}
		}
		idf := map[string]float64{}
		for _, feature := range documents.keys {
			df := documents.counts[feature]
			if df <= maxDocuments {
				idf[feature] = math.Log((float64(len(pool))+1.0)/float64(df+1)) + 1
			}
		}
		m.idfs[kind] = idf
	}
	for kind := range 2 {
		m.index[kind] = map[string][]posting{}
	}
	for i, f := range poolFeatures {
		v := m.weigh(f)
		for kind := range 2 {
			w := v.kind(kind)
			for _, feature := range w.keys {
				m.index[kind][feature] = append(m.index[kind][feature], posting{i, w.values[feature]})
			}
		}
	}
	return m
}

func (f features) kind(kind int) *tally {
	if kind == 0 {
		return f.words
	}
	return f.grams
}

func (v vectors) kind(kind int) weights {
	if kind == 0 {
		return v.words
	}
	return v.grams
}

// textFeatures is SimilarMatcher#features: words (numbers and codes out)
// and the character 3-grams of " words joined ".
func textFeatures(text string) features {
	words := newTally()
	var kept []string
	for _, word := range unicodeWord.FindAllString(rubyDowncase(text), -1) {
		if hasLetter(word) && !isCode(word) {
			kept = append(kept, word)
			words.add(word, 1)
		}
	}
	grams := newTally()
	padded := []rune(" " + strings.Join(kept, " ") + " ")
	for i := 0; i+similarGram <= len(padded); i++ {
		grams.add(string(padded[i:i+similarGram]), 1)
	}
	return features{words: words, grams: grams}
}

// weigh is SimilarMatcher#weigh: sublinear tf × idf, L2-normalized, features
// the pool does not know (or finds too common) left out.
func (m *similarMatcher) weigh(f features) vectors {
	var out [2]weights
	for kind := range 2 {
		counts := f.kind(kind)
		w := weights{values: map[string]float64{}}
		for _, feature := range counts.keys {
			idf, ok := m.idfs[kind][feature]
			if !ok {
				continue
			}
			w.keys = append(w.keys, feature)
			w.values[feature] = (1 + math.Log(float64(counts.counts[feature]))) * idf
		}
		squares := make([]float64, len(w.keys))
		for i, feature := range w.keys {
			value := w.values[feature]
			squares[i] = float64(value * value)
		}
		norm := math.Sqrt(rubySum(squares))
		if norm == 0 {
			out[kind] = weights{values: map[string]float64{}}
			continue
		}
		for _, feature := range w.keys {
			w.values[feature] /= norm
		}
		out[kind] = w
	}
	return vectors{words: out[0], grams: out[1]}
}

// agreed is SimilarMatcher#agreed(transaction, :merchant_id): the merchant
// every neighbour at or above the threshold has, when there are at least
// min_neighbours of them.
func (m *similarMatcher) agreed(t *transaction) (string, bool) {
	query := m.weigh(textFeatures(t.entry.name))
	sums := map[int]float64{}
	var order []int
	for kind := range 2 {
		w := query.kind(kind)
		for _, feature := range w.keys {
			weight := w.values[feature]
			for _, p := range m.index[kind][feature] {
				if _, seen := sums[p.index]; !seen {
					order = append(order, p.index)
				}
				sums[p.index] = sums[p.index] + float64(weight*p.weight)/2
			}
		}
	}
	var values []string
	for _, i := range order {
		if sums[i] >= m.threshold && m.pool[i].id != t.id {
			values = append(values, *m.pool[i].merchantID)
		}
	}
	if len(values) < m.minNeighbours || len(values) == 0 {
		return "", false
	}
	for _, value := range values[1:] {
		if value != values[0] {
			return "", false
		}
	}
	return values[0], true
}
