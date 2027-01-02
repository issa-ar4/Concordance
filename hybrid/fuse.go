// Package hybrid blends the keyword (BM25) and meaning (vector) result
// lists with reciprocal rank fusion.
//
// Reciprocal rank fusion (Cormack, Clarke and Büttcher, 2009) scores each
// document by summing 1 / (k0 + rank) over the lists it appears in, where
// rank counts from 1. It uses only ranks, never the lists' own scores, and
// that is the point here: a BM25 score is an unbounded sum of term weights
// and a cosine similarity sits between -1 and 1, so adding or averaging
// the raw scores would need a normalisation tuned to each corpus and query.
// Ranks are on the same scale in every list. k0, 60 in the paper, flattens
// the curve so that being first is worth only a little more than being
// tenth, and a document both lists rank fairly high beats one that only one
// list ranks first. Each list's contribution is multiplied by its weight,
// the knob for trusting one kind of evidence more than the other.
package hybrid

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// DefaultK0 is the paper's constant.
const DefaultK0 = 60.0

// Ranking is one result list, best first, with the weight its ranks count
// for. A document may appear in it once.
type Ranking struct {
	Name   string
	Weight float64
	IDs    []uint64
}

// Fused is one document in the blended list.
type Fused struct {
	ID    uint64
	Score float64
	// Ranks holds the document's rank, from 1, in each input list in the
	// order given, or 0 where the list doesn't have it.
	Ranks []int
}

// best is the document's best rank over the lists that have it.
func (f Fused) best() int {
	b := math.MaxInt
	for _, r := range f.Ranks {
		if r > 0 && r < b {
			b = r
		}
	}
	return b
}

// Fuse blends the rankings and returns the k best, highest score first.
// Ties go to the document with the better best rank, then the lower ID, so
// the order never depends on map iteration. A weight of 0 leaves a list
// out of the scores, though its ranks are still reported.
func Fuse(rankings []Ranking, k0 float64, k int) ([]Fused, error) {
	if k0 < 0 || math.IsNaN(k0) || math.IsInf(k0, 0) {
		return nil, fmt.Errorf("hybrid: k0 must be a finite number, 0 or more; got %v", k0)
	}
	byID := map[uint64]*Fused{}
	var order []uint64
	for li, r := range rankings {
		if r.Weight < 0 || math.IsNaN(r.Weight) || math.IsInf(r.Weight, 0) {
			return nil, fmt.Errorf("hybrid: weight of %q must be a finite number, 0 or more; got %v", r.Name, r.Weight)
		}
		for i, id := range r.IDs {
			f, ok := byID[id]
			if !ok {
				f = &Fused{ID: id, Ranks: make([]int, len(rankings))}
				byID[id] = f
				order = append(order, id)
			}
			if f.Ranks[li] != 0 {
				return nil, errors.New("hybrid: " + r.Name + " lists a document twice")
			}
			f.Ranks[li] = i + 1
			f.Score += r.Weight / (k0 + float64(i+1))
		}
	}
	out := make([]Fused, len(order))
	for i, id := range order {
		out[i] = *byID[id]
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if ab, bb := a.best(), b.best(); ab != bb {
			return ab < bb
		}
		return a.ID < b.ID
	})
	if k >= 0 && len(out) > k {
		out = out[:k]
	}
	return out, nil
}
