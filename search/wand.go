package search

import (
	"fmt"
	"slices"
	"sync"

	"github.com/issa-ar4/concordance/index"
)

// WAND ("weak AND", Broder et al. 2003) finds the same top k as scoring
// every matching document, while skipping most of them.
//
// Each query term gets an upper bound: the highest score it gives any
// document in the segment. The terms' postings cursors are kept sorted by
// the document they sit on. Once the heap holds k hits, a document can only
// get in by beating the k-th score, the threshold. Adding up the bounds in
// cursor order, the first cursor at which the sum passes the threshold is
// the pivot: no document before the pivot's document can reach the
// threshold, because only the terms before the pivot could be in it. So
// those cursors jump straight to the pivot's document, and only a document
// that every cursor up to the pivot agrees on is scored in full.
//
// It applies to queries that are a single term or an OR of terms, the
// common case and the one a plain search box produces. Phrases, AND and
// exclusions use the exhaustive path.
//
// Results are identical to the exhaustive path, scores to the last bit:
// terms are added in query order, as eval adds them, and documents are
// visited in increasing number, so a document skipped for tying the
// threshold would also have lost the tie to a lower-numbered hit.

// wandTerms returns the query's terms in order if WAND can answer it.
func wandTerms(q Query) ([]string, bool) {
	switch q := q.(type) {
	case TermQuery:
		return []string{q.Term}, true
	case BoolQuery:
		if q.Must || len(q.MustNot) > 0 {
			return nil, false
		}
		terms := make([]string, 0, len(q.Should))
		for _, c := range q.Should {
			t, ok := c.(TermQuery)
			if !ok {
				return nil, false
			}
			terms = append(terms, t.Term)
		}
		return terms, len(terms) > 0
	}
	return nil, false
}

type boundKey struct {
	segment *index.Index
	term    string
	bm25    BM25
	avg     float64
	idf     float64
}

// bounds caches each term's highest score per segment. Working one out reads
// the term's whole postings list once; after that every query reuses it.
// A later step stores these maxima in the index itself, per block.
type bounds struct {
	mu sync.Mutex
	m  map[boundKey]float64
}

func (s *Searcher) upperBound(x *index.Index, term string, idf float64, st stats) (float64, error) {
	key := boundKey{x, term, s.BM25, st.avg, idf}
	s.bounds.mu.Lock()
	if v, ok := s.bounds.m[key]; ok {
		s.bounds.mu.Unlock()
		return v, nil
	}
	s.bounds.mu.Unlock()
	r, ok, err := x.Postings(term)
	if err != nil || !ok {
		return 0, err
	}
	best := 0.0
	for r.Next() {
		best = max(best, s.BM25.TermScore(idf, r.Freq(), x.Length(r.Doc()), st.avg))
	}
	if err := r.Err(); err != nil {
		return 0, err
	}
	// The sum of bounds and the sum of scores are added in different
	// orders, so allow for a few units of rounding.
	best = best*(1+1e-12) + 1e-300
	s.bounds.mu.Lock()
	if s.bounds.m == nil {
		s.bounds.m = map[boundKey]float64{}
	}
	s.bounds.m[key] = best
	s.bounds.mu.Unlock()
	return best, nil
}

type cursor struct {
	r     *index.PostingsReader
	idf   float64
	bound float64
	order int // the term's place in the query
}

// WANDStats counts what a WAND search did, for benchmarks and tests.
type WANDStats struct {
	Scored  int // documents scored in full
	Pivots  int // pivot selections, scored or skipped
	Skipped int // cursor jumps past documents that couldn't make the top k
}

func (s *Searcher) wand(terms []string, k int, st stats) (*TopK, WANDStats, error) {
	top := NewTopK(k)
	var ws WANDStats
	idfs := make([]float64, len(terms))
	present := make([]bool, len(terms))
	for i, t := range terms {
		if df := s.docFreq(t); df > 0 {
			idfs[i], present[i] = IDF(df, st.docs), true
		}
	}
	for seg, x := range s.Segments {
		var cs []*cursor
		for i, t := range terms {
			if !present[i] {
				continue
			}
			r, ok, err := x.Postings(t)
			if err != nil {
				return nil, ws, fmt.Errorf("postings of %q: %w", t, err)
			}
			if !ok || !r.Next() {
				if ok && r.Err() != nil {
					return nil, ws, r.Err()
				}
				continue
			}
			b, err := s.upperBound(x, t, idfs[i], st)
			if err != nil {
				return nil, ws, err
			}
			cs = append(cs, &cursor{r: r, idf: idfs[i], bound: b, order: i})
		}
		matched := make([]*cursor, 0, len(cs))
		for len(cs) > 0 {
			slices.SortFunc(cs, func(a, b *cursor) int {
				if a.r.Doc() != b.r.Doc() {
					if a.r.Doc() < b.r.Doc() {
						return -1
					}
					return 1
				}
				return a.order - b.order
			})
			threshold, full := top.Threshold()
			pivot, sum := -1, 0.0
			for i, c := range cs {
				sum += c.bound
				if !full || sum > threshold {
					pivot = i
					break
				}
			}
			if pivot < 0 {
				break // even every term together can't beat the threshold
			}
			ws.Pivots++
			doc := cs[pivot].r.Doc()
			if cs[0].r.Doc() == doc {
				matched = matched[:0]
				for _, c := range cs {
					if c.r.Doc() == doc {
						matched = append(matched, c)
					}
				}
				slices.SortFunc(matched, func(a, b *cursor) int { return a.order - b.order })
				score := 0.0
				for _, c := range matched {
					score += s.BM25.TermScore(c.idf, c.r.Freq(), x.Length(doc), st.avg)
				}
				ws.Scored++
				top.Push(Hit{Doc: st.bases[seg] + doc, Score: score})
				for _, c := range matched {
					c.r.Next()
				}
			} else {
				for _, c := range cs[:pivot] {
					if c.r.Doc() < doc {
						c.r.Advance(doc)
						ws.Skipped++
					}
				}
			}
			live := cs[:0]
			for _, c := range cs {
				if err := c.r.Err(); err != nil {
					return nil, ws, err
				}
				if !c.r.Done() {
					live = append(live, c)
				}
			}
			cs = live
		}
	}
	return top, ws, nil
}
