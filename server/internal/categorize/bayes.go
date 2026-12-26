package categorize

import (
	"math"
	"slices"
	"strings"
)

const (
	bayesMinTrainingTransactions = 20
	bayesMinCategories           = 2
	bayesAmountMaxZ              = 3.0
	bayesAmountVarianceShrink    = 2.0
	bayesAmountMinVariance       = 0.001
	bayesModelVersion            = "bayes-2"
)

// classModel is one category's token counts.
type classModel struct {
	counts      *tally
	fieldTotals map[string]int
	docs        int
	total       int
}

// stats are [n, Σx, Σx²].
type stats struct {
	n      int
	sum    float64
	sumSq  float64
	exists bool
}

// bayes is Family::BayesCategorizer over a loaded training set.
type bayes struct {
	settings   BayesSettings
	training   []*transaction
	categories []string
	models     map[string]*classModel

	allCounts      map[string]int
	allFieldTotals map[string]int
	vocabulary     map[string]int
	usable         map[string]bool
	amounts        map[string]*stats
	seenDirections int
}

func newBayes(settings BayesSettings, training []*transaction) *bayes {
	b := &bayes{settings: settings, training: training, models: map[string]*classModel{}}
	for _, t := range training {
		category := *t.categoryID
		model, ok := b.models[category]
		if !ok {
			model = &classModel{counts: newTally(), fieldTotals: map[string]int{}}
			b.models[category] = model
			b.categories = append(b.categories, category)
		}
		model.docs++
		for _, token := range b.tokens(t) {
			model.counts.add(token, 1)
		}
	}
	for _, category := range b.categories {
		model := b.models[category]
		for _, token := range model.counts.keys {
			count := model.counts.counts[token]
			model.fieldTotals[b.field(token)] += count
			model.total += count
		}
	}
	if b.enoughTrainingData() {
		b.prepare()
	}
	return b
}

func (b *bayes) enoughTrainingData() bool {
	return len(b.training) >= bayesMinTrainingTransactions && len(b.categories) >= bayesMinCategories
}

func (b *bayes) prepare() {
	b.allCounts = map[string]int{}
	b.allFieldTotals = map[string]int{}
	b.vocabulary = map[string]int{}
	var order []string
	for _, category := range b.categories {
		model := b.models[category]
		for _, token := range model.counts.keys {
			if _, seen := b.allCounts[token]; !seen {
				order = append(order, token)
			}
			b.allCounts[token] += model.counts.counts[token]
		}
		for field, count := range model.fieldTotals {
			b.allFieldTotals[field] += count
		}
	}
	for _, token := range order {
		b.vocabulary[b.field(token)]++
	}
	b.usable = map[string]bool{}
	even := 1.0 / float64(len(b.categories))
	for _, token := range order {
		if !b.settings.SpreadFilter || strings.HasPrefix(token, "account:") {
			b.usable[token] = true
			continue
		}
		rates := make([]float64, len(b.categories))
		for i, category := range b.categories {
			model := b.models[category]
			if model.total != 0 {
				rates[i] = float64(model.counts.counts[token]) / float64(model.total)
			}
		}
		if slices.Max(rates)/rubySum(rates) >= even+b.settings.SpreadMargin {
			b.usable[token] = true
		}
	}
	b.amountStats()
}

// tokens is BayesCategorizer#tokens_for.
func (b *bayes) tokens(t *transaction) []string {
	tokens := wordTokens(b.settings, t)
	if b.settings.MerchantField && t.merchantID != nil {
		tokens = append(tokens, "merchant:"+*t.merchantID)
	}
	if b.settings.AccountField {
		tokens = append(tokens, "account:"+t.entry.accountID)
	}
	if b.settings.Binary {
		unique := make([]string, 0, len(tokens))
		for _, token := range tokens {
			if !slices.Contains(unique, token) {
				unique = append(unique, token)
			}
		}
		tokens = unique
	}
	return tokens
}

func (b *bayes) field(token string) string {
	if !b.settings.SeparateFields {
		return "all"
	}
	switch {
	case strings.HasPrefix(token, "merchant:"):
		return "merchant"
	case strings.HasPrefix(token, "account:"):
		return "account"
	}
	return "words"
}

func (b *bayes) pickable(category string) bool {
	model := b.models[category]
	return model != nil && int64(model.docs) >= b.settings.MinCategoryExamples
}

// classify is BayesCategorizer#classify: the most likely category and its
// score, when it clears the threshold and the category may be picked.
func (b *bayes) classify(t *transaction) (string, float64, bool) {
	categories, probabilities := b.probabilities(t)
	if len(categories) == 0 {
		return "", 0, false
	}
	best := 0
	for i := range probabilities {
		if probabilities[i] > probabilities[best] {
			best = i
		}
	}
	if probabilities[best] < b.settings.Threshold || !b.pickable(categories[best]) {
		return "", 0, false
	}
	return categories[best], probabilities[best], true
}

func (b *bayes) probabilities(t *transaction) ([]string, []float64) {
	if !b.enoughTrainingData() {
		return nil, nil
	}
	var known []string
	evidence := false
	for _, token := range b.tokens(t) {
		if b.usable[token] {
			known = append(known, token)
			evidence = evidence || !strings.HasPrefix(token, "account:")
		}
	}
	if !evidence {
		return nil, nil
	}
	scores := make([]float64, len(b.categories))
	for i, category := range b.categories {
		model := b.models[category]
		likelihoods := make([]float64, len(known))
		for j, token := range known {
			likelihoods[j] = b.tokenLogLikelihood(token, model)
		}
		tokenLikelihood := rubySum(likelihoods)
		amountLikelihood := 0.0
		if b.settings.AmountField {
			amountLikelihood = b.amountLogLikelihood(category, t)
		}
		if b.settings.Complement {
			scores[i] = float64(b.logPrior(category)-tokenLikelihood) - amountLikelihood
		} else {
			scores[i] = float64(b.logPrior(category)+tokenLikelihood) + amountLikelihood
		}
	}
	return b.categories, softmax(scores)
}

func (b *bayes) logPrior(category string) float64 {
	if !b.settings.Prior {
		return math.Log(1.0 / float64(len(b.categories)))
	}
	return math.Log(float64(b.models[category].docs) / float64(len(b.training)))
}

func (b *bayes) tokenLogLikelihood(token string, model *classModel) float64 {
	field := b.field(token)
	count := model.counts.counts[token]
	total := model.fieldTotals[field]
	if b.settings.Complement {
		count = b.allCounts[token] - count
		total = b.allFieldTotals[field] - total
	}
	smoothing := b.settings.Smoothing
	numerator := float64(count) + smoothing
	denominator := float64(total) + float64(smoothing*float64(b.vocabulary[field]))
	return math.Log(numerator / denominator)
}

func (b *bayes) direction(t *transaction) string {
	if !b.settings.AmountByDirection {
		return "all"
	}
	if t.entry.amount.IsNegative() {
		return "in"
	}
	return "out"
}

func logAmount(t *transaction) float64 {
	amount, _ := t.entry.amount.Abs().Float64()
	return math.Log10(math.Max(amount, 0.01))
}

func (b *bayes) stat(key string) *stats {
	s, ok := b.amounts[key]
	if !ok {
		return &stats{}
	}
	return s
}

func (b *bayes) amountStats() {
	b.amounts = map[string]*stats{}
	for _, t := range b.training {
		x := logAmount(t)
		direction := b.direction(t)
		currency := t.entry.currency
		category := *t.categoryID
		for _, key := range []string{category + "|" + direction, direction, category + "|" + direction + "|" + currency, "|" + direction + "|" + currency} {
			s, ok := b.amounts[key]
			if !ok {
				s = &stats{exists: true}
				b.amounts[key] = s
			}
			s.n++
			s.sum += x
			s.sumSq += float64(x * x)
		}
	}
	for _, direction := range []string{"in", "out"} {
		if b.stat(direction).exists {
			b.seenDirections++
		}
	}
}

func (b *bayes) amountLogLikelihood(category string, t *transaction) float64 {
	direction := b.direction(t)
	if !b.stat(direction).exists {
		return 0
	}
	smoothing := b.settings.Smoothing
	logLikelihood := 0.0
	if b.settings.AmountByDirection {
		ownCount := b.stat(category + "|" + direction).n
		ownSize := b.models[category].docs
		count, size := ownCount, ownSize
		if b.settings.Complement {
			count, size = b.stat(direction).n-ownCount, len(b.training)-ownSize
		}
		logLikelihood = math.Log((float64(count) + smoothing) / (float64(size) + float64(smoothing*float64(b.seenDirections))))
	}
	all := b.stat("|" + direction + "|" + t.entry.currency)
	if !all.exists {
		return logLikelihood
	}
	own := b.stat(category + "|" + direction + "|" + t.entry.currency)
	side := *own
	if b.settings.Complement {
		side = stats{n: all.n - own.n, sum: all.sum - own.sum, sumSq: all.sumSq - own.sumSq}
	}
	n := side.n
	if n <= 0 || all.n < 2 {
		return logLikelihood
	}
	allMean := all.sum / float64(all.n)
	overallVariance := math.Max(all.sumSq/float64(all.n)-float64(allMean*allMean), bayesAmountMinVariance)
	mean := side.sum / float64(n)
	variance := math.Max(side.sumSq/float64(n)-float64(mean*mean), 0.0)
	variance = (float64(float64(n)*variance) + float64(bayesAmountVarianceShrink*overallVariance)) / (float64(n) + bayesAmountVarianceShrink)
	variance = math.Max(variance, bayesAmountMinVariance)
	z := (logAmount(t) - mean) / math.Sqrt(variance)
	z = math.Max(-bayesAmountMaxZ, math.Min(bayesAmountMaxZ, z))
	return float64(logLikelihood-float64(0.5*math.Log(float64(2*math.Pi*variance)))) - float64(0.5*float64(z*z))
}

func softmax(scores []float64) []float64 {
	highest := slices.Max(scores)
	exps := make([]float64, len(scores))
	for i, score := range scores {
		exps[i] = math.Exp(score - highest)
	}
	sum := rubySum(exps)
	for i := range exps {
		exps[i] /= sum
	}
	return exps
}
