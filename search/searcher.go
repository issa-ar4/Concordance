package search

import (
	"fmt"
	"sort"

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

// Searcher answers queries against an index made of one or more segments.
// Scores use statistics from the whole index (document count, average
// length and each term's document frequency summed over every segment), so
// a document scores the same however the index happens to be split.
// Document numbers in results run across segments: the first segment's
// documents come first, then the next segment's, and so on.
type Searcher struct {
	Segments []*index.Index
	Analyzer analysis.Analyzer
	BM25     BM25
}

// NewSearcher uses the default analyzer and BM25 settings, the same
// analyzer the index was built with.
func NewSearcher(segments ...*index.Index) *Searcher {
	return &Searcher{Segments: segments, BM25: DefaultBM25}
}

// Search returns the k best documents for query, best first. The query is
// analyzed exactly like the documents, and a document matches if it holds
// any query term. Its score is the sum of BM25 over the distinct query
// terms it holds; a word typed twice counts once.
func (s *Searcher) Search(query string, k int) ([]Result, error) {
	if k <= 0 {
		return nil, nil
	}
	bases := make([]uint32, len(s.Segments))
	var docs int
	var totalLength uint64
	for i, x := range s.Segments {
		bases[i] = uint32(docs)
		docs += x.Docs()
		totalLength += x.TotalLength()
	}
	avg := 0.0
	if docs > 0 {
		avg = float64(totalLength) / float64(docs)
	}
	scores := map[uint32]float64{}
	seen := map[string]bool{}
	readers := make([]*index.PostingsReader, len(s.Segments))
	for _, term := range s.Analyzer.Terms(query) {
		if seen[term] {
			continue
		}
		seen[term] = true
		df := 0
		for i, x := range s.Segments {
			r, ok, err := x.Postings(term)
			if err != nil {
				return nil, fmt.Errorf("postings of %q: %w", term, err)
			}
			readers[i] = nil
			if ok {
				readers[i] = r
				df += r.Len()
			}
		}
		if df == 0 {
			continue
		}
		idf := IDF(df, docs)
		for i, r := range readers {
			if r == nil {
				continue
			}
			x := s.Segments[i]
			for r.Next() {
				d := r.Doc()
				scores[bases[i]+d] += s.BM25.TermScore(idf, r.Freq(), x.Length(d), avg)
			}
			if err := r.Err(); err != nil {
				return nil, fmt.Errorf("postings of %q: %w", term, err)
			}
		}
	}
	top := NewTopK(k)
	for d, sc := range scores {
		top.Push(Hit{Doc: d, Score: sc})
	}
	hits := top.Results()
	out := make([]Result, len(hits))
	for i, h := range hits {
		seg := sort.Search(len(bases), func(j int) bool { return bases[j] > h.Doc }) - 1
		x, local := s.Segments[seg], h.Doc-bases[seg]
		st := x.Stored(local)
		out[i] = Result{Doc: h.Doc, ID: x.ID(local), Title: st.Title, URL: st.URL, Score: h.Score}
	}
	return out, nil
}
