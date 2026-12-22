package search

import (
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/index"
)

func build(t *testing.T, docs ...string) *index.Index {
	t.Helper()
	b := index.NewBuilder(analysis.Analyzer{})
	for i, text := range docs {
		if _, err := b.AddDocument(uint64(100+i), "", "", text); err != nil {
			t.Fatal(err)
		}
	}
	x, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestIDFByHand(t *testing.T) {
	// ln(1 + (10 - 1 + 0.5) / (1 + 0.5)) = ln(1 + 9.5/1.5)
	if got, want := IDF(1, 10), math.Log(1+9.5/1.5); !near(got, want) {
		t.Fatalf("IDF(1, 10) = %v, want %v", got, want)
	}
	if IDF(10, 10) <= 0 {
		t.Fatal("a term in every document must still score above zero")
	}
	if IDF(1, 1000) <= IDF(100, 1000) {
		t.Fatal("a rarer term must be worth more")
	}
}

func TestTermScoreByHand(t *testing.T) {
	p := BM25{K1: 1.2, B: 0.75}
	// tf 2, doc twice the average length: norm = 0.25 + 0.75*2 = 1.75.
	got := p.TermScore(1.0, 2, 20, 10)
	want := 2 * 2.2 / (2 + 1.2*1.75)
	if !near(got, want) {
		t.Fatalf("TermScore = %v, want %v", got, want)
	}
	// More occurrences help, with diminishing returns, up to (k1+1) * idf.
	s1, s2, s50 := p.TermScore(1, 1, 10, 10), p.TermScore(1, 2, 10, 10), p.TermScore(1, 50, 10, 10)
	if !(s1 < s2 && s2 < s50 && s50 < 2.2 && s2-s1 > (s50-s2)/48) {
		t.Fatalf("saturation: %v %v %v", s1, s2, s50)
	}
	// B = 0 ignores length; B = 1 penalizes the long document more.
	noLength, half, full := BM25{K1: 1.2, B: 0}, BM25{K1: 1.2, B: 0.5}, BM25{K1: 1.2, B: 1}
	if !near(noLength.TermScore(1, 3, 100, 10), noLength.TermScore(1, 3, 1, 10)) {
		t.Fatal("B = 0 should ignore document length")
	}
	if full.TermScore(1, 3, 100, 10) >= half.TermScore(1, 3, 100, 10) {
		t.Fatal("higher B should penalize a long document more")
	}
	// K1 = 0 makes frequency irrelevant: any occurrence scores idf.
	flat := BM25{K1: 0, B: 0.75}
	if !near(flat.TermScore(2, 7, 30, 10), 2) {
		t.Fatal("K1 = 0 should score every occurrence count the same")
	}
}

func TestSearchScoresByHand(t *testing.T) {
	x := build(t,
		"mercury planet",          // doc 0
		"mercury mercury element", // doc 1
		"venus planet",            // doc 2
		"earth",                   // doc 3
	)
	s := NewSearcher(x)
	got, err := s.Search("mercury planet", 10)
	if err != nil {
		t.Fatal(err)
	}
	avg := x.AverageLength() // (2+3+2+1)/4 = 2
	idfM, idfP := IDF(2, 4), IDF(2, 4)
	p := DefaultBM25
	want := map[uint32]float64{
		0: p.TermScore(idfM, 1, 2, avg) + p.TermScore(idfP, 1, 2, avg),
		1: p.TermScore(idfM, 2, 3, avg),
		2: p.TermScore(idfP, 1, 2, avg),
	}
	if len(got) != 3 {
		t.Fatalf("got %d results, want 3: %+v", len(got), got)
	}
	for _, r := range got {
		if !near(r.Score, want[r.Doc]) {
			t.Errorf("doc %d scored %v, want %v", r.Doc, r.Score, want[r.Doc])
		}
		if r.ID != uint64(100+r.Doc) {
			t.Errorf("doc %d has id %d", r.Doc, r.ID)
		}
	}
	if got[0].Doc != 0 {
		t.Fatalf("the document with both terms should rank first, got %+v", got)
	}
}

func TestSearchQueryIsAnalyzedLikeDocuments(t *testing.T) {
	x := build(t, "The connected planets of the Solar System", "Cats and dogs")
	s := NewSearcher(x)
	got, _ := s.Search("CONNECTING Planet", 5)
	if len(got) != 1 || got[0].Doc != 0 {
		t.Fatalf("stemmed, case-folded query found %+v", got)
	}
	repeated, _ := s.Search("planet planet planet", 5)
	single, _ := s.Search("planet", 5)
	if !near(repeated[0].Score, single[0].Score) {
		t.Fatal("a repeated query word should count once")
	}
}

func TestSearchEmptyCases(t *testing.T) {
	x := build(t, "alpha beta", "beta gamma")
	s := NewSearcher(x)
	for _, q := range []string{"", "the of and", "zebra", "   "} {
		if got, err := s.Search(q, 10); err != nil || len(got) != 0 {
			t.Errorf("Search(%q) = %v, %v; want nothing", q, got, err)
		}
	}
	if got, _ := s.Search("beta", 0); got != nil {
		t.Errorf("k = 0 returned %v", got)
	}
	if got, _ := s.Search("beta", 1); len(got) != 1 || got[0].Doc != 0 {
		t.Errorf("k = 1 returned %v; ties go to the lower doc", got)
	}
}

func TestTopKMatchesAFullSort(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for trial := 0; trial < 200; trial++ {
		n := rng.IntN(300)
		k := rng.IntN(40)
		var all []Hit
		top := NewTopK(k)
		for d := 0; d < n; d++ {
			// Few distinct scores, so ties are common.
			h := Hit{Doc: uint32(d), Score: float64(rng.IntN(20))}
			all = append(all, h)
			top.Push(h)
		}
		slices.SortFunc(all, func(a, b Hit) int {
			if better(a, b) {
				return -1
			}
			if better(b, a) {
				return 1
			}
			return 0
		})
		want := all[:min(k, len(all))]
		if got := top.Results(); !slices.Equal(got, want) {
			t.Fatalf("trial %d (n=%d k=%d): got %v want %v", trial, n, k, got, want)
		}
	}
}

func TestTopKThreshold(t *testing.T) {
	top := NewTopK(2)
	if _, full := top.Threshold(); full {
		t.Fatal("empty heap reports a threshold")
	}
	top.Push(Hit{1, 5})
	top.Push(Hit{2, 9})
	if th, full := top.Threshold(); !full || th != 5 {
		t.Fatalf("threshold = %v, %v", th, full)
	}
	if top.Push(Hit{3, 4}) {
		t.Fatal("a hit below the threshold got in")
	}
	if !top.Push(Hit{4, 6}) {
		t.Fatal("a hit above the threshold was turned away")
	}
	if th, _ := top.Threshold(); th != 6 {
		t.Fatalf("threshold after replacement = %v", th)
	}
	if NewTopK(0).Push(Hit{1, 1}) {
		t.Fatal("k = 0 kept a hit")
	}
}

func TestSearchAfterSegmentRoundTrip(t *testing.T) {
	b := index.NewBuilder(analysis.Analyzer{})
	_, _ = b.AddDocument(5, "Mercury (planet)", "https://example.org/Mercury", "Mercury is the closest planet to the Sun.")
	_, _ = b.AddDocument(9, "April", "https://example.org/April", "April is the fourth month.")
	x, _ := b.Build()
	loaded, err := index.DecodeSegment(index.EncodeSegment(x))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := NewSearcher(loaded).Search("closest planet", 3)
	if len(got) != 1 || got[0].ID != 5 || got[0].Title != "Mercury (planet)" || got[0].URL != "https://example.org/Mercury" {
		t.Fatalf("got %+v", got)
	}
}

// TestSegmentsScoreLikeOneIndex indexes the same documents into one segment
// and into many, and checks every query gives the same documents in the same
// order with the same scores. Statistics are summed across segments, so
// splitting an index must not change a single score.
func TestSegmentsScoreLikeOneIndex(t *testing.T) {
	vocab := []string{"red", "green", "blue", "fox", "dog", "cat", "runs", "jumps", "quick", "lazy", "river"}
	rng := rand.New(rand.NewPCG(5, 5))
	docs := make([]string, 120)
	for i := range docs {
		var words []string
		for range 2 + rng.IntN(20) {
			words = append(words, vocab[rng.IntN(len(vocab))])
		}
		docs[i] = strings.Join(words, " ")
	}
	whole := build(t, docs...)

	w, err := index.OpenWriter(t.TempDir(), index.WriterOptions{FlushDocs: 7, MergeFactor: 5})
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range docs {
		if err := w.Add(uint64(100+i), "", "", text); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	segs := w.SegmentDocs()
	if len(segs) < 3 {
		t.Fatalf("want several segments to search across, got %v", segs)
	}
	parts, err := index.OpenSegments(w.Dir())
	if err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{"fox", "quick red fox", "lazy dog river", "cat cat jumps", "missing"} {
		want, err := NewSearcher(whole).Search(q, 15)
		if err != nil {
			t.Fatal(err)
		}
		got, err := NewSearcher(parts...).Search(q, 15)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%q: %d results across %d segments, %d in one", q, len(got), len(segs), len(want))
		}
		for i := range want {
			if got[i].ID != want[i].ID || got[i].Doc != want[i].Doc || got[i].Score != want[i].Score {
				t.Fatalf("%q result %d: segments gave %+v, one index gave %+v", q, i, got[i], want[i])
			}
		}
	}
}
