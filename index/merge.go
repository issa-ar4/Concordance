package index

import (
	"fmt"
	"math"
)

// Merge combines segments into one. Documents keep their order: the first
// segment's documents come first, then the second's, and so on, each
// renumbered by the number of documents before it. Terms are merged in sorted
// order with one cursor per segment, so only one term's postings are decoded
// at a time.
func Merge(xs ...*Index) (*Index, error) {
	out := &Index{}
	bases := make([]uint32, len(xs))
	var docs uint64
	for i, x := range xs {
		bases[i] = uint32(docs)
		docs += uint64(x.Docs())
		if docs > math.MaxUint32 {
			return nil, fmt.Errorf("index: merged segment would hold %d documents", docs)
		}
		out.ids = append(out.ids, x.ids...)
		out.lengths = append(out.lengths, x.lengths...)
		for d := 0; d < x.Docs(); d++ {
			out.stored = append(out.stored, x.Stored(uint32(d)))
		}
		out.totalLength += x.totalLength
	}

	cursor := make([]int, len(xs))
	var list []Posting
	for {
		term, found := "", false
		for i, x := range xs {
			if cursor[i] < x.dict.Len() {
				if t := x.dict.terms[cursor[i]]; !found || t < term {
					term, found = t, true
				}
			}
		}
		if !found {
			break
		}
		list = list[:0]
		var totalFreq uint64
		for i, x := range xs {
			if cursor[i] >= x.dict.Len() || x.dict.terms[cursor[i]] != term {
				continue
			}
			info := x.dict.entries[cursor[i]]
			cursor[i]++
			ps, err := DecodePostings(x.postings[info.Offset : info.Offset+info.Length])
			if err != nil {
				return nil, fmt.Errorf("index: merging %q: %w", term, err)
			}
			for _, p := range ps {
				p.Doc += bases[i]
				list = append(list, p)
			}
			totalFreq += info.TotalFreq
		}
		start := len(out.postings)
		var err error
		if out.postings, err = EncodePostings(out.postings, list, out.Length); err != nil {
			return nil, fmt.Errorf("index: merging %q: %w", term, err)
		}
		out.dict.terms = append(out.dict.terms, term)
		out.dict.entries = append(out.dict.entries, TermInfo{
			DocFreq:   uint32(len(list)),
			TotalFreq: totalFreq,
			Offset:    uint64(start),
			Length:    uint64(len(out.postings) - start),
		})
	}
	return out, nil
}

// TieredPolicy decides which segments to merge. A segment's tier is how many
// times Factor its size is over FlushDocs: a fresh flush is tier 0, ten of
// those merged are tier 1, and so on. Whenever Factor neighbouring segments
// share a tier, they merge into one segment of the next tier.
//
// Every flush adds a tier-0 segment at the end, so the segment list reads
// like a counter in base Factor: an index of N documents has at most about
// Factor-1 segments per tier and log base Factor of N/FlushDocs tiers, and
// each document is rewritten once per tier it climbs.
type TieredPolicy struct {
	FlushDocs int // documents per flushed segment
	Factor    int // segments of one tier that merge together
}

// Tier is the tier of a segment holding docs documents.
func (p TieredPolicy) Tier(docs int) int {
	tier, limit := 0, max(p.FlushDocs, 1)
	for docs > limit && limit <= math.MaxInt/p.Factor {
		limit *= p.Factor
		tier++
	}
	return tier
}

// Find returns the first run of Factor adjacent segments in the same tier,
// as the half-open range [start, end) of positions in sizes, oldest first.
// ok is false when nothing needs merging.
func (p TieredPolicy) Find(sizes []int) (start, end int, ok bool) {
	if p.Factor < 2 {
		return 0, 0, false
	}
	for start = 0; start < len(sizes); {
		tier := p.Tier(sizes[start])
		end = start + 1
		for end < len(sizes) && p.Tier(sizes[end]) == tier {
			end++
		}
		if end-start >= p.Factor {
			return start, start + p.Factor, true
		}
		start = end
	}
	return 0, 0, false
}
