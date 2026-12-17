package analysis

// stopwords are the words too common to help ranking: they show up in nearly
// every article, so BM25 gives them almost no weight while their postings
// lists would be the largest in the index. The list is short on purpose. Words
// like "who", "when" or "not" change what a query means, so they stay.
var stopwords = map[string]struct{}{}

func init() {
	for _, w := range []string{
		"a", "an", "and", "are", "as", "at", "be", "but", "by", "for",
		"from", "had", "has", "have", "he", "her", "his", "if", "in", "into",
		"is", "it", "its", "of", "on", "or", "she", "such", "that", "the",
		"their", "then", "there", "these", "they", "this", "to", "was", "were",
		"which", "will", "with",
	} {
		stopwords[w] = struct{}{}
	}
}

// IsStopword reports whether a normalized term is on the stopword list.
func IsStopword(term string) bool {
	_, ok := stopwords[term]
	return ok
}

// Analyzer runs the whole text pipeline used for both documents and queries,
// so the two always agree on what a term is.
type Analyzer struct {
	// KeepStopwords leaves stopwords in the output. Off by default.
	KeepStopwords bool
}

// Analyze tokenizes text and drops stopwords. A dropped stopword still uses up
// its position, so "Tower of London" keeps "tower" and "london" two apart, and
// a phrase query can tell it from "Tower London".
func (a Analyzer) Analyze(text string) []Token {
	tokens := Tokenize(text)
	if a.KeepStopwords {
		return tokens
	}
	kept := tokens[:0]
	for _, t := range tokens {
		if !IsStopword(t.Term) {
			kept = append(kept, t)
		}
	}
	return kept
}

// Terms is Analyze without positions or offsets, for callers that only need
// the words.
func (a Analyzer) Terms(text string) []string {
	tokens := a.Analyze(text)
	terms := make([]string, len(tokens))
	for i, t := range tokens {
		terms[i] = t.Term
	}
	return terms
}
