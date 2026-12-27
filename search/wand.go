package search

import (
	"fmt"
	"math"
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
// Block-max WAND (Ding and Suel, SIGIR 2011) adds a second check. The
// postings are stored in blocks of 128, and the skip table gives each
// block's impacts, from which the highest score any document in the block
// can get follows exactly. Once WAND has picked a
// pivot document, the block bounds of the terms up to the pivot, at that
// document, are added up. If even that sum can't beat the threshold, no
// document up to the end of the shortest of those blocks can, so every one
// of those cursors jumps past it in one go, without decoding the blocks in
// between. The whole-segment bounds are loose for common terms, whose best
// document scores far above a typical one; block bounds are much tighter,
// which is where the extra skipping comes from.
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
// Per-block maxima are in the postings themselves (PostingsReader.BlockMax).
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
	best = slack(best)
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

	// The block bound last worked out, good for documents up to blockLast.
	// Pivots move forward, so most checks reuse it.
	blockLast  uint32
	blockBest  float64
	blockEnded bool // the list ends before the last document asked about
	blockKnown bool
}

// blockBound is the most c's term can add to doc's score, and the last
// document its block covers; ok is false if the list ends before doc.
func (s *Searcher) blockBound(c *cursor, doc uint32, avg float64) (best float64, last uint32, ok bool) {
	if c.blockKnown && (c.blockEnded || doc <= c.blockLast) {
		return c.blockBest, c.blockLast, !c.blockEnded
	}
	last, impacts, ok := c.r.BlockMax(doc)
	c.blockKnown, c.blockEnded, c.blockLast, c.blockBest = true, !ok, last, 0
	if !ok {
		return 0, 0, false
	}
	for _, im := range impacts {
		c.blockBest = max(c.blockBest, s.BM25.TermScore(c.idf, int(im.Freq), im.Len, avg))
	}
	c.blockBest = slack(c.blockBest)
	return c.blockBest, last, true
}

// WANDStats counts what a WAND search did, for benchmarks and tests.
type WANDStats struct {
	Scored  int // documents scored in full
	Pivots  int // pivot selections, scored or skipped
	Skipped int // cursor jumps past documents that couldn't make the top k
	// BlockSkips counts pivots that the block bounds ruled out, each one a
	// jump past the end of the shortest block involved.
	BlockSkips int
}

// slack allows for rounding between a sum of bounds and a sum of scores,
// which are added in different orders.
func slack(x float64) float64 { return x*(1+1e-12) + 1e-300 }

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
			if full && !s.PlainWAND {
				// Every cursor sitting on the pivot document counts too,
				// or the block sum would leave out terms that are there.
				for pivot+1 < len(cs) && cs[pivot+1].r.Doc() == doc {
					pivot++
				}
				blockSum, end := 0.0, uint64(math.MaxUint32)+1
				for _, c := range cs[:pivot+1] {
					best, last, ok := s.blockBound(c, doc, st.avg)
					if !ok {
						continue // this list ends before doc
					}
					blockSum += best
					end = min(end, uint64(last)+1)
				}
				if blockSum <= threshold {
					// Nothing in [doc, end) can beat the threshold: only
					// the cursors up to the pivot can be in it, each within
					// the block it has at doc. Cursors after the pivot are
					// further on, so the jump stops at the first of them.
					if pivot+1 < len(cs) {
						end = min(end, uint64(cs[pivot+1].r.Doc()))
					}
					ws.BlockSkips++
					for _, c := range cs[:pivot+1] {
						if end > math.MaxUint32 {
							for c.r.Next() {
							} // past the end of every block
						} else if uint64(c.r.Doc()) < end {
							c.r.Advance(uint32(end))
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
					continue
				}
			}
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
