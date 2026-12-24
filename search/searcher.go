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
// analyzed exactly like the documents. Words in double quotes form a phrase
// that must appear in that order; other words match on their own. A document
// matches if it holds any loose term or any phrase, and its score is the sum
// of BM25 over the distinct loose terms it holds plus each phrase it holds.
// A word typed twice counts once.
//
// A phrase is scored like one term whose frequency is the number of times
// the phrase occurs and whose IDF is the sum of its terms' IDFs, which is how
// Lucene scores phrases.
func (s *Searcher) Search(query string, k int) ([]Result, error) {
	if k <= 0 {
		return nil, nil
	}
	st := s.stats()
	scores := map[uint32]float64{}
	loose, quoted := splitQuery(query)
	seen := map[string]bool{}
	for _, term := range s.Analyzer.Terms(loose) {
		if seen[term] {
			continue
		}
		seen[term] = true
		if err := s.scoreTerm(term, st, scores); err != nil {
			return nil, err
		}
	}
	for _, text := range quoted {
		p := ParsePhrase(s.Analyzer, text)
		switch {
		case len(p.Terms) == 0:
			continue
		case len(p.Terms) == 1:
			// A one-word phrase is just that word.
			if !seen[p.Terms[0]] {
				seen[p.Terms[0]] = true
				if err := s.scoreTerm(p.Terms[0], st, scores); err != nil {
					return nil, err
				}
			}
		default:
			if seen[p.String()] {
				continue
			}
			seen[p.String()] = true
			if err := s.scorePhrase(p, st, scores); err != nil {
				return nil, err
			}
		}
	}
	return s.top(scores, st.bases, k), nil
}

// stats are the whole-index numbers every score uses.
type stats struct {
	bases []uint32 // first global document number of each segment
	docs  int
	avg   float64
}

func (s *Searcher) stats() stats {
	st := stats{bases: make([]uint32, len(s.Segments))}
	var totalLength uint64
	for i, x := range s.Segments {
		st.bases[i] = uint32(st.docs)
		st.docs += x.Docs()
		totalLength += x.TotalLength()
	}
	if st.docs > 0 {
		st.avg = float64(totalLength) / float64(st.docs)
	}
	return st
}

// docFreq is how many documents across all segments hold term.
func (s *Searcher) docFreq(term string) int {
	df := 0
	for _, x := range s.Segments {
		if info, ok := x.Dictionary().Lookup(term); ok {
			df += int(info.DocFreq)
		}
	}
	return df
}

func (s *Searcher) scoreTerm(term string, st stats, scores map[uint32]float64) error {
	df := s.docFreq(term)
	if df == 0 {
		return nil
	}
	idf := IDF(df, st.docs)
	for i, x := range s.Segments {
		r, ok, err := x.Postings(term)
		if err != nil {
			return fmt.Errorf("postings of %q: %w", term, err)
		}
		if !ok {
			continue
		}
		for r.Next() {
			d := r.Doc()
			scores[st.bases[i]+d] += s.BM25.TermScore(idf, r.Freq(), x.Length(d), st.avg)
		}
		if err := r.Err(); err != nil {
			return fmt.Errorf("postings of %q: %w", term, err)
		}
	}
	return nil
}

func (s *Searcher) scorePhrase(p Phrase, st stats, scores map[uint32]float64) error {
	idf := 0.0
	for _, term := range p.Terms {
		df := s.docFreq(term)
		if df == 0 {
			return nil
		}
		idf += IDF(df, st.docs)
	}
	for i, x := range s.Segments {
		matches, err := matchPhrase(x, p)
		if err != nil {
			return fmt.Errorf("phrase %s: %w", p, err)
		}
		for _, m := range matches {
			scores[st.bases[i]+m.doc] += s.BM25.TermScore(idf, m.freq, x.Length(m.doc), st.avg)
		}
	}
	return nil
}

// top keeps the k best-scoring documents and looks up what to show for them.
func (s *Searcher) top(scores map[uint32]float64, bases []uint32, k int) []Result {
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
	return out
}
