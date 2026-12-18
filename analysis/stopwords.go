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
	// NoStem leaves terms as the tokenizer wrote them instead of reducing
	// them to Porter stems. Off by default.
	NoStem bool
}

// Analyze tokenizes text, drops stopwords and stems what is left. A dropped
// stopword still uses up its position, so "Tower of London" keeps "tower" and
// "london" two apart, and a phrase query can tell it from "Tower London".
// Stopwords are matched before stemming, against the words as written.
func (a Analyzer) Analyze(text string) []Token {
	tokens := Tokenize(text)
	kept := tokens[:0]
	for _, t := range tokens {
		if !a.KeepStopwords && IsStopword(t.Term) {
			continue
		}
		if !a.NoStem && stemmable(t.Term) {
			t.Term = Stem(t.Term)
		}
		kept = append(kept, t)
	}
	return kept
}

// stemmable reports whether a term is plain English letters. The Porter
// stemmer knows only English suffixes, so numbers ("1990s"), words with an
// apostrophe and words from other scripts are indexed as written.
func stemmable(term string) bool {
	for i := 0; i < len(term); i++ {
		if term[i] < 'a' || term[i] > 'z' {
			return false
		}
	}
	return term != ""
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
