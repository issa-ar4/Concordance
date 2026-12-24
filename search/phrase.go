package search

import (
	"fmt"
	"strings"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/index"
)

// Phrase is a run of terms that must appear in order, each at a fixed
// distance from the first. Offsets come from the analyzer's positions, so a
// stopword dropped from the middle of a phrase still leaves its gap: "Tower
// of London" matches "Tower of London" and "tower in london", but not
// "Tower London".
type Phrase struct {
	Terms   []string
	Offsets []int // Offsets[i] is Terms[i]'s distance from Terms[0]
}

// ParsePhrase analyzes text the way documents are analyzed and keeps the
// terms' relative positions.
func ParsePhrase(a analysis.Analyzer, text string) Phrase {
	tokens := a.Analyze(text)
	p := Phrase{}
	for _, t := range tokens {
		p.Terms = append(p.Terms, t.Term)
		p.Offsets = append(p.Offsets, t.Pos-tokens[0].Pos)
	}
	return p
}

func (p Phrase) String() string { return `"` + strings.Join(p.Terms, " ") + `"` }

// phraseFreq counts the places where every term sits at its offset from the
// first. positions[i] is term i's sorted positions in one document. Each
// list is walked once, so the cost is linear in their total length.
func phraseFreq(positions [][]uint32, offsets []int) int {
	cursor := make([]int, len(positions))
	count := 0
next:
	for _, first := range positions[0] {
		start := int(first) - offsets[0]
		for i := 1; i < len(positions); i++ {
			want := start + offsets[i]
			list := positions[i]
			for cursor[i] < len(list) && int(list[cursor[i]]) < want {
				cursor[i]++
			}
			if cursor[i] == len(list) {
				break next // no later start can work either
			}
			if int(list[cursor[i]]) != want {
				continue next
			}
		}
		count++
	}
	return count
}

// phraseMatch is one document in a segment that holds the phrase.
type phraseMatch struct {
	doc  uint32
	freq int
}

// matchPhrase finds the documents of one segment that hold the phrase and
// how many times. It walks the terms' postings together, always advancing
// the lists that are behind the furthest document seen, so only documents
// holding every term have their positions compared.
func matchPhrase(x *index.Index, p Phrase) ([]phraseMatch, error) {
	readers := make([]*index.PostingsReader, len(p.Terms))
	for i, term := range p.Terms {
		r, ok, err := x.Postings(term)
		if err != nil {
			return nil, fmt.Errorf("postings of %q: %w", term, err)
		}
		if !ok {
			return nil, nil // a missing term means no document matches
		}
		if !r.Next() {
			return nil, r.Err()
		}
		readers[i] = r
	}
	var out []phraseMatch
	positions := make([][]uint32, len(readers))
	for {
		target := uint32(0)
		for _, r := range readers {
			target = max(target, r.Doc())
		}
		aligned := true
		for _, r := range readers {
			for r.Doc() < target {
				if !r.Next() {
					return out, r.Err()
				}
			}
			if r.Doc() != target {
				aligned = false
			}
		}
		if !aligned {
			continue
		}
		for i, r := range readers {
			positions[i] = r.Positions()
		}
		if f := phraseFreq(positions, p.Offsets); f > 0 {
			out = append(out, phraseMatch{doc: target, freq: f})
		}
		if !readers[0].Next() {
			return out, readers[0].Err()
		}
	}
}

// splitQuery pulls double-quoted phrases out of a query. Everything outside
// quotes is returned as loose text. An unclosed quote runs to the end.
func splitQuery(query string) (loose string, phrases []string) {
	var b strings.Builder
	for {
		open := strings.IndexByte(query, '"')
		if open < 0 {
			b.WriteString(query)
			break
		}
		b.WriteString(query[:open])
		b.WriteByte(' ')
		rest := query[open+1:]
		end := strings.IndexByte(rest, '"')
		if end < 0 {
			phrases = append(phrases, rest)
			break
		}
		phrases = append(phrases, rest[:end])
		query = rest[end+1:]
	}
	return b.String(), phrases
}
