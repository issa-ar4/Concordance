package index

import (
	"slices"
	"strings"
)

// TermInfo is what the dictionary stores for one term.
type TermInfo struct {
	DocFreq   uint32 // documents containing the term
	TotalFreq uint64 // occurrences across all documents
	Offset    uint64 // where its postings start in the postings bytes
	Length    uint64 // how many bytes they take
}

// Dictionary maps terms to their TermInfo. Terms are kept sorted, so a lookup
// is a binary search and terms sharing a prefix sit next to each other,
// which prefix queries and the on-disk format will both use.
type Dictionary struct {
	terms   []string
	entries []TermInfo
}

// Len is the number of distinct terms.
func (d *Dictionary) Len() int { return len(d.terms) }

// Lookup finds a term.
func (d *Dictionary) Lookup(term string) (TermInfo, bool) {
	i, ok := slices.BinarySearch(d.terms, term)
	if !ok {
		return TermInfo{}, false
	}
	return d.entries[i], true
}

// Term returns the i-th term in sorted order and its info.
func (d *Dictionary) Term(i int) (string, TermInfo) { return d.terms[i], d.entries[i] }

// WithPrefix returns the range [lo, hi) of term numbers that start with prefix.
func (d *Dictionary) WithPrefix(prefix string) (lo, hi int) {
	lo, _ = slices.BinarySearch(d.terms, prefix)
	hi = lo
	for hi < len(d.terms) && strings.HasPrefix(d.terms[hi], prefix) {
		hi++
	}
	return lo, hi
}
