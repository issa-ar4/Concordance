package index

import (
	"fmt"
	"math"
	"slices"

	"github.com/issa-ar4/concordance/analysis"
)

// Builder collects analyzed documents in memory and turns them into an
// index. Documents get numbers 0, 1, 2… in the order they are added, so
// every postings list is already sorted and the gaps between numbers stay
// small. The document's own ID from the dump is kept beside its number.
type Builder struct {
	analyzer analysis.Analyzer
	ids      []uint64
	lengths  []uint32
	stored   []Stored
	seen     map[uint64]bool
	postings map[string][]Posting
}

// NewBuilder returns an empty builder that analyzes text with a.
func NewBuilder(a analysis.Analyzer) *Builder {
	return &Builder{analyzer: a, seen: map[uint64]bool{}, postings: map[string][]Posting{}}
}

// Add analyzes text and adds it as the next document, under the external id.
// It returns the document's number.
func (b *Builder) Add(id uint64, text string) (uint32, error) {
	return b.AddTokens(id, b.analyzer.Analyze(text))
}

// AddDocument indexes text like Add and keeps the title, URL and text as
// stored fields, returned with search results and used for snippets. The title is indexed along with the
// text, so an article can be found by its own name.
func (b *Builder) AddDocument(id uint64, title, url, text string) (uint32, error) {
	doc, err := b.AddTokens(id, b.analyzer.Analyze(title+"\n\n"+text))
	if err != nil {
		return 0, err
	}
	b.stored[doc] = Stored{Title: title, URL: url, Text: text}
	return doc, nil
}

// AddTokens adds an already analyzed document. Token positions must not go
// down, as the analyzer guarantees.
func (b *Builder) AddTokens(id uint64, tokens []analysis.Token) (uint32, error) {
	if b.seen[id] {
		return 0, fmt.Errorf("index: document id %d added twice", id)
	}
	if len(b.ids) == math.MaxUint32 {
		return 0, fmt.Errorf("index: too many documents")
	}
	doc := uint32(len(b.ids))
	last := -1
	for _, t := range tokens {
		if t.Pos < last || t.Pos > math.MaxUint32 {
			return 0, fmt.Errorf("index: document %d has position %d after %d", id, t.Pos, last)
		}
		last = t.Pos
	}
	for _, t := range tokens {
		list := b.postings[t.Term]
		if n := len(list); n > 0 && list[n-1].Doc == doc {
			p := &list[n-1]
			if pos := uint32(t.Pos); pos != p.Positions[len(p.Positions)-1] {
				p.Positions = append(p.Positions, pos)
			}
			continue
		}
		b.postings[t.Term] = append(list, Posting{Doc: doc, Positions: []uint32{uint32(t.Pos)}})
	}
	b.seen[id] = true
	b.ids = append(b.ids, id)
	b.stored = append(b.stored, Stored{})
	// The length BM25 uses is the number of terms indexed, not counting
	// dropped stopwords.
	b.lengths = append(b.lengths, uint32(len(tokens)))
	return doc, nil
}

// Docs is the number of documents added so far.
func (b *Builder) Docs() int { return len(b.ids) }

// Build encodes every postings list and the term dictionary. The builder can
// keep taking documents afterwards; a later Build includes them.
func (b *Builder) Build() (*Index, error) {
	terms := make([]string, 0, len(b.postings))
	for t := range b.postings {
		terms = append(terms, t)
	}
	slices.Sort(terms)

	idx := &Index{
		ids:     slices.Clone(b.ids),
		lengths: slices.Clone(b.lengths),
		stored:  slices.Clone(b.stored),
		dict:    Dictionary{terms: terms, entries: make([]TermInfo, len(terms))},
	}
	var total uint64
	for _, n := range b.lengths {
		total += uint64(n)
	}
	idx.totalLength = total
	for i, t := range terms {
		list := b.postings[t]
		start := len(idx.postings)
		var err error
		idx.postings, err = EncodePostings(idx.postings, list, idx.Length)
		if err != nil {
			return nil, fmt.Errorf("term %q: %w", t, err)
		}
		freq := 0
		for _, p := range list {
			freq += p.Freq()
		}
		idx.dict.entries[i] = TermInfo{
			DocFreq:   uint32(len(list)),
			TotalFreq: uint64(freq),
			Offset:    uint64(start),
			Length:    uint64(len(idx.postings) - start),
		}
	}
	return idx, nil
}
