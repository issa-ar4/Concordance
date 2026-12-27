package search

import (
	"fmt"
	"testing"

	"github.com/issa-ar4/concordance/internal/synth"
)

// TestWANDMatchesExhaustive runs the same queries both ways on a corpus split
// into segments and requires identical results: the same documents in the
// same order with bit-identical scores.
func TestWANDMatchesExhaustive(t *testing.T) {
	c, err := synth.Build(synth.Spec{Docs: 3000, Vocab: 4000, MeanLen: 60, Zipf: 1.1, Seed: 1}, 700)
	if err != nil {
		t.Fatal(err)
	}
	wand := NewSearcher(c.Segments...)
	full := NewSearcher(c.Segments...)
	full.Exhaustive = true
	queries := synth.Queries(c.Words, 150, 2)
	// Single common words and repeats too.
	queries = append(queries, c.Words[0], c.Words[5]+" "+c.Words[5], c.Words[3]+" "+c.Words[9]+" "+c.Words[40])
	scored, total := 0, 0
	for _, q := range queries {
		for _, k := range []int{1, 10, 100} {
			got, ws, err := wand.SearchWithStats(Parse(wand.Analyzer, q), k)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := full.Search(q, k)
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("%q k=%d:\nWAND       %v\nexhaustive %v", q, k, got, want)
			}
			if k == 10 {
				scored += ws.Scored
				total += matching(t, full, q)
			}
		}
	}
	// WAND has to skip some matching documents; how many depends on the
	// corpus, and the benchmark measures it at a realistic size.
	if scored >= total {
		t.Fatalf("WAND scored %d of %d matching documents", scored, total)
	}
	t.Logf("k=10: WAND scored %d of %d matching documents", scored, total)
}

func matching(t *testing.T, s *Searcher, q string) int {
	t.Helper()
	docs := 0
	for _, x := range s.Segments {
		docs += x.Docs()
	}
	all, err := s.Search(q, docs)
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

func TestWANDOnlyTakesOROfTerms(t *testing.T) {
	a := NewSearcher().Analyzer
	for q, want := range map[string]bool{
		"planet":               true,
		"planet moon star":     true,
		"planet OR moon":       true,
		"planet AND moon":      false,
		`"red planet" moon`:    false,
		"planet -moon":         false,
		"(planet OR moon) sun": false,
	} {
		if _, got := wandTerms(Parse(a, q)); got != want {
			t.Errorf("%q: WAND = %v, want %v", q, got, want)
		}
	}
}

// TestBlockMaxMatchesPlainWANDAndSkipsMore checks the three ways agree on
// every query and that block bounds rule out pivots plain WAND has to score
// or step through. The corpus spans many blocks per common term.
func TestBlockMaxMatchesPlainWANDAndSkipsMore(t *testing.T) {
	c, err := synth.Build(synth.Spec{Docs: 20000, Vocab: 6000, MeanLen: 60, Zipf: 1.1, Seed: 4}, 7000)
	if err != nil {
		t.Fatal(err)
	}
	bmw := NewSearcher(c.Segments...)
	plain := NewSearcher(c.Segments...)
	plain.PlainWAND = true
	full := NewSearcher(c.Segments...)
	full.Exhaustive = true
	queries := synth.Queries(c.Words, 120, 5)
	queries = append(queries, c.Words[0], c.Words[1]+" "+c.Words[2], c.Words[0]+" "+c.Words[0])
	var b, p WANDStats
	for _, q := range queries {
		parsed := Parse(bmw.Analyzer, q)
		for _, k := range []int{1, 10, 50} {
			got, bs, err := bmw.SearchWithStats(parsed, k)
			if err != nil {
				t.Fatal(err)
			}
			mid, ps, err := plain.SearchWithStats(parsed, k)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := full.SearchQuery(parsed, k)
			if fmt.Sprint(got) != fmt.Sprint(want) || fmt.Sprint(mid) != fmt.Sprint(want) {
				t.Fatalf("%q k=%d:\nblock-max %v\nWAND      %v\nexhaustive %v", q, k, got, mid, want)
			}
			if k == 10 {
				b.Scored += bs.Scored
				b.BlockSkips += bs.BlockSkips
				p.Scored += ps.Scored
				p.BlockSkips += ps.BlockSkips
			}
		}
	}
	if p.BlockSkips != 0 {
		t.Fatalf("plain WAND used block bounds %d times", p.BlockSkips)
	}
	if b.BlockSkips == 0 || b.Scored >= p.Scored {
		t.Fatalf("block-max scored %d (block skips %d), plain WAND scored %d", b.Scored, b.BlockSkips, p.Scored)
	}
	t.Logf("k=10: block-max scored %d with %d block skips, plain WAND scored %d", b.Scored, b.BlockSkips, p.Scored)
}
