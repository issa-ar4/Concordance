package search

import (
	"fmt"
	"sort"
	"sync"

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
	// Snippet is set when the searcher's SnippetWords is above zero.
	Snippet Snippet
	text    string // the article body, kept only until its snippet is made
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
	// SnippetWords is the length of each result's snippet; 0 makes none.
	SnippetWords int
	// Exhaustive turns WAND off, scoring every matching document. The
	// results are the same; it is for benchmarks and tests.
	Exhaustive bool
	// PlainWAND turns off block-max WAND's per-block bounds and uses only
	// each term's bound for the whole segment, for comparison.
	PlainWAND bool

	bounds bounds

	byIDOnce sync.Once
	byID     map[uint64]uint32 // article ID -> document number
}

// NewSearcher uses the default analyzer and BM25 settings, the same
// analyzer the index was built with.
func NewSearcher(segments ...*index.Index) *Searcher {
	return &Searcher{Segments: segments, BM25: DefaultBM25}
}

// Search returns the k best documents for query, best first. See query.go
// for the syntax. An article's score is the sum of BM25 over the matching
// clauses it holds: each distinct term, and each phrase scored like one
// term whose frequency is the number of times the phrase occurs and whose
// IDF is the sum of its terms' IDFs, which is how Lucene scores phrases.
// Excluded clauses only filter; they add nothing to the score.
func (s *Searcher) Search(query string, k int) ([]Result, error) {
	return s.SearchQuery(Parse(s.Analyzer, query), k)
}

// SearchQuery runs an already parsed query.
func (s *Searcher) SearchQuery(q Query, k int) ([]Result, error) {
	results, _, err := s.SearchWithStats(q, k)
	return results, err
}

// SearchWithStats is SearchQuery that also says how much work WAND did; the
// stats are zero when the query took the exhaustive path.
func (s *Searcher) SearchWithStats(q Query, k int) ([]Result, WANDStats, error) {
	var ws WANDStats
	if k <= 0 || q == nil {
		return nil, ws, nil
	}
	st := s.stats()
	var top *TopK
	if terms, ok := wandTerms(q); ok && !s.Exhaustive {
		t, stats, err := s.wand(terms, k, st)
		if err != nil {
			return nil, ws, err
		}
		top, ws = t, stats
	} else {
		scores, err := s.eval(q, st)
		if err != nil {
			return nil, ws, err
		}
		top = NewTopK(k)
		for d, sc := range scores {
			top.Push(Hit{Doc: d, Score: sc})
		}
	}
	results := s.results(top.Results(), st.bases)
	if s.SnippetWords > 0 {
		terms := HighlightTerms(q)
		for i := range results {
			results[i].Snippet = MakeSnippet(s.Analyzer, results[i].text, terms, s.SnippetWords)
			results[i].text = ""
		}
	}
	return results, ws, nil
}

// eval returns every matching document with its score. Keys are global
// document numbers.
func (s *Searcher) eval(q Query, st stats) (map[uint32]float64, error) {
	switch q := q.(type) {
	case TermQuery:
		scores := map[uint32]float64{}
		return scores, s.scoreTerm(q.Term, st, scores)
	case PhraseQuery:
		scores := map[uint32]float64{}
		return scores, s.scorePhrase(q.Phrase, st, scores)
	case BoolQuery:
		var out map[uint32]float64
		for i, c := range q.Should {
			m, err := s.eval(c, st)
			if err != nil {
				return nil, err
			}
			switch {
			case i == 0:
				out = m
			case q.Must:
				for d, sc := range out {
					if add, ok := m[d]; ok {
						out[d] = sc + add
					} else {
						delete(out, d)
					}
				}
			default:
				for d, sc := range m {
					out[d] += sc
				}
			}
		}
		if out == nil {
			return map[uint32]float64{}, nil
		}
		for _, c := range q.MustNot {
			m, err := s.eval(c, st)
			if err != nil {
				return nil, err
			}
			for d := range m {
				delete(out, d)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("search: unknown query type %T", q)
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

// results looks up what to show for each hit.
func (s *Searcher) results(hits []Hit, bases []uint32) []Result {
	out := make([]Result, len(hits))
	for i, h := range hits {
		seg := sort.Search(len(bases), func(j int) bool { return bases[j] > h.Doc }) - 1
		x, local := s.Segments[seg], h.Doc-bases[seg]
		st := x.Stored(local)
		out[i] = Result{Doc: h.Doc, ID: x.ID(local), Title: st.Title, URL: st.URL, Score: h.Score, text: st.Text}
	}
	return out
}

// Lookup returns what to show for the article with this ID, with a zero
// score, for results that came from somewhere other than this searcher,
// such as the vector index. The ID map is built on first use.
func (s *Searcher) Lookup(id uint64) (Result, bool) {
	s.byIDOnce.Do(func() {
		s.byID = map[uint64]uint32{}
		var base uint32
		for _, x := range s.Segments {
			for d := 0; d < x.Docs(); d++ {
				s.byID[x.ID(uint32(d))] = base + uint32(d)
			}
			base += uint32(x.Docs())
		}
	})
	doc, ok := s.byID[id]
	if !ok {
		return Result{}, false
	}
	return s.results([]Hit{{Doc: doc}}, s.stats().bases)[0], true
}
