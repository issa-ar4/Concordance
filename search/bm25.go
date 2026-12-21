// Package search ranks documents for a query.
//
// This step scores with BM25 and keeps the best k with a min-heap, visiting
// every document that contains a query term. WAND, which skips documents
// that can't make the top k, comes in milestone 5.
package search

import "math"

// BM25 holds the two tuning knobs of the Okapi BM25 ranking function.
//
// K1 sets how quickly repeated occurrences of a term stop adding to the
// score: the tenth "mercury" in an article is worth much less than the
// first. B sets how much a long document is penalized for having more room
// to mention terms by chance: 0 ignores length, 1 normalizes fully.
type BM25 struct {
	K1 float64
	B  float64
}

// DefaultBM25 uses the values most search engines ship with.
var DefaultBM25 = BM25{K1: 1.2, B: 0.75}

// IDF is how much a term is worth given that docFreq of docs documents
// contain it. Rare terms are worth more. This is the form Lucene uses, with
// a 1 inside the logarithm so it is never negative, even for a term in
// every document.
func IDF(docFreq, docs int) float64 {
	return math.Log(1 + (float64(docs)-float64(docFreq)+0.5)/(float64(docFreq)+0.5))
}

// TermScore is one term's contribution to a document's score: its IDF times
// a saturating function of how often it appears, normalized by the
// document's length against the average.
func (p BM25) TermScore(idf float64, freq int, docLen uint32, avgLen float64) float64 {
	tf := float64(freq)
	norm := 1 - p.B
	if avgLen > 0 {
		norm += p.B * float64(docLen) / avgLen
	}
	return idf * tf * (p.K1 + 1) / (tf + p.K1*norm)
}
