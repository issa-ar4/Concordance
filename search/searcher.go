package search

import (
	"fmt"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/index"
)

// Result is a hit with what to show for it.
type Result struct {
	Doc   uint32
	ID    uint64
	Title string
	URL   string
	Score float64
}

// Searcher answers queries against one index.
type Searcher struct {
	Index    *index.Index
	Analyzer analysis.Analyzer
	BM25     BM25
}

// NewSearcher uses the default analyzer and BM25 settings, the same
// analyzer the index was built with.
func NewSearcher(x *index.Index) *Searcher {
	return &Searcher{Index: x, BM25: DefaultBM25}
}

// Search returns the k best documents for query, best first. The query is
// analyzed exactly like the documents, and a document matches if it holds
// any query term. Its score is the sum of BM25 over the distinct query
// terms it holds; a word typed twice counts once.
func (s *Searcher) Search(query string, k int) ([]Result, error) {
	if k <= 0 {
		return nil, nil
	}
	x := s.Index
	docs, avg := x.Docs(), x.AverageLength()
	scores := map[uint32]float64{}
	seen := map[string]bool{}
	for _, term := range s.Analyzer.Terms(query) {
		if seen[term] {
			continue
		}
		seen[term] = true
		r, ok, err := x.Postings(term)
		if err != nil {
			return nil, fmt.Errorf("postings of %q: %w", term, err)
		}
		if !ok {
			continue
		}
		idf := IDF(r.Len(), docs)
		for r.Next() {
			d := r.Doc()
			scores[d] += s.BM25.TermScore(idf, r.Freq(), x.Length(d), avg)
		}
		if err := r.Err(); err != nil {
			return nil, fmt.Errorf("postings of %q: %w", term, err)
		}
	}
	top := NewTopK(k)
	for d, sc := range scores {
		top.Push(Hit{Doc: d, Score: sc})
	}
	hits := top.Results()
	out := make([]Result, len(hits))
	for i, h := range hits {
		st := x.Stored(h.Doc)
		out[i] = Result{Doc: h.Doc, ID: x.ID(h.Doc), Title: st.Title, URL: st.URL, Score: h.Score}
	}
	return out, nil
}
