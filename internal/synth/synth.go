// Package synth makes synthetic corpora and queries for benchmarks and
// tests: made-up words drawn from a Zipf distribution, as word frequencies in
// real text roughly are, so a few words appear in most documents and most
// words in very few. It stands in for Wikipedia where the dump can't be
// downloaded; numbers measured on it describe the code, not Wikipedia.
package synth

import (
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/index"
)

// Spec describes a corpus.
type Spec struct {
	Docs    int
	Vocab   int     // distinct words
	MeanLen int     // average document length in words
	Zipf    float64 // exponent, about 1.1 for English
	Seed    uint64
}

// Corpus is the words, most frequent first, and the documents' segments.
type Corpus struct {
	Words    []string
	Segments []*index.Index
}

// Words returns n made-up words that the analyzer keeps exactly as they are
// (no stemming changes them, none is a stopword), so a query typed with
// them finds the same terms that were indexed.
func Words(n int, seed uint64) []string {
	rng := rand.New(rand.NewPCG(seed, 99))
	a := analysis.Analyzer{}
	cons, vows := "bcdfghjklmnpqrstvwxz", "aeiou"
	seen := map[string]bool{}
	var out []string
	for len(out) < n {
		var b strings.Builder
		for s := 0; s < 2+rng.IntN(3); s++ {
			b.WriteByte(cons[rng.IntN(len(cons))])
			b.WriteByte(vows[rng.IntN(len(vows))])
		}
		b.WriteByte(cons[rng.IntN(len(cons))])
		w := b.String()
		if seen[w] {
			continue
		}
		if terms := a.Terms(w); len(terms) != 1 || terms[0] != w {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

// Build makes the corpus, flushing a segment every perSegment documents
// (0 for one segment).
func Build(spec Spec, perSegment int) (*Corpus, error) {
	if spec.Docs <= 0 || spec.Vocab <= 1 || spec.MeanLen <= 0 || spec.Zipf <= 1 {
		return nil, fmt.Errorf("synth: bad spec %+v", spec)
	}
	words := Words(spec.Vocab, spec.Seed)
	rng := rand.New(rand.NewPCG(spec.Seed, 7))
	zipf := rand.NewZipf(rand.New(rand.NewPCG(spec.Seed, 8)), spec.Zipf, 1, uint64(spec.Vocab-1))
	c := &Corpus{Words: words}
	b := index.NewBuilder(analysis.Analyzer{})
	inSegment := 0
	for d := 0; d < spec.Docs; d++ {
		// Lengths vary from a fifth of the mean to about twice it.
		n := spec.MeanLen/5 + rng.IntN(spec.MeanLen*9/5+1)
		tokens := make([]analysis.Token, n)
		for i := range tokens {
			tokens[i] = analysis.Token{Term: words[zipf.Uint64()], Pos: i}
		}
		if _, err := b.AddTokens(uint64(d+1), tokens); err != nil {
			return nil, err
		}
		inSegment++
		if perSegment > 0 && inSegment == perSegment {
			x, err := b.Build()
			if err != nil {
				return nil, err
			}
			c.Segments = append(c.Segments, x)
			b, inSegment = index.NewBuilder(analysis.Analyzer{}), 0
		}
	}
	if inSegment > 0 || len(c.Segments) == 0 {
		x, err := b.Build()
		if err != nil {
			return nil, err
		}
		c.Segments = append(c.Segments, x)
	}
	return c, nil
}

// Queries returns n queries of two to four words: one common word (frequency
// rank 10 to 300) and the rest less common (rank 300 to 20,000, or the
// vocabulary's end). Real search queries mix one or two broad words with
// more specific ones, which is the case top-k pruning has to handle well.
func Queries(words []string, n int, seed uint64) []string {
	rng := rand.New(rand.NewPCG(seed, 11))
	pick := func(lo, hi int) string {
		hi = min(hi, len(words))
		lo = min(lo, hi-1)
		return words[lo+rng.IntN(hi-lo)]
	}
	out := make([]string, n)
	for i := range out {
		q := []string{pick(10, 300)}
		for j := 0; j < 1+rng.IntN(3); j++ {
			q = append(q, pick(300, 20000))
		}
		rng.Shuffle(len(q), func(a, b int) { q[a], q[b] = q[b], q[a] })
		out[i] = strings.Join(q, " ")
	}
	return out
}
