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
