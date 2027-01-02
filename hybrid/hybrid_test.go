package hybrid

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/index"
	"github.com/issa-ar4/concordance/search"
	"github.com/issa-ar4/concordance/vector"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-12 }

func TestFuseByHand(t *testing.T) {
	got, err := Fuse([]Ranking{
		{Name: "bm25", Weight: 1, IDs: []uint64{1, 2, 3}},
		{Name: "vector", Weight: 1, IDs: []uint64{3, 4, 1}},
	}, 60, -1)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint64]float64{
		1: 1.0/61 + 1.0/63,
		2: 1.0 / 62,
		3: 1.0/63 + 1.0/61,
		4: 1.0 / 62,
	}
	if len(got) != 4 {
		t.Fatalf("%d fused documents, want 4", len(got))
	}
	for _, f := range got {
		if !near(f.Score, want[f.ID]) {
			t.Fatalf("doc %d scored %v, want %v", f.ID, f.Score, want[f.ID])
		}
	}
	// 1 and 3 tie on score and on best rank (both first somewhere), so the
	// lower ID leads; 2 and 4 tie on both too.
	order := []uint64{got[0].ID, got[1].ID, got[2].ID, got[3].ID}
	if !reflect.DeepEqual(order, []uint64{1, 3, 2, 4}) {
		t.Fatalf("order %v, want [1 3 2 4]", order)
	}
	if !reflect.DeepEqual(got[0].Ranks, []int{1, 3}) || !reflect.DeepEqual(got[2].Ranks, []int{2, 0}) {
		t.Fatalf("ranks %v and %v", got[0].Ranks, got[2].Ranks)
	}
}

func TestWeightsShiftTheBlend(t *testing.T) {
	lists := func(wb, wv float64) []Ranking {
		return []Ranking{
			{Name: "bm25", Weight: wb, IDs: []uint64{10, 20}},
			{Name: "vector", Weight: wv, IDs: []uint64{30, 20}},
		}
	}
	// Equal weights: 20 is second in both lists, which beats first in one.
	if got, _ := Fuse(lists(1, 1), 60, 1); got[0].ID != 20 {
		t.Fatalf("equal weights put %d first", got[0].ID)
	}
	// With k0 = 1, trusting BM25 three times as much makes its first result
	// win: 3/2 > 3/3 + 1/3.
	if got, _ := Fuse(lists(3, 1), 1, 1); got[0].ID != 10 {
		t.Fatalf("k0 1, bm25 weight 3 put %d first", got[0].ID)
	}
	// With k0 = 60 the same weight isn't enough: 3/61 < 3/62 + 1/62. The
	// flat curve is what makes agreement between the lists count.
	if got, _ := Fuse(lists(3, 1), 60, 1); got[0].ID != 20 {
		t.Fatalf("k0 60, bm25 weight 3 put %d first", got[0].ID)
	}
	// Weight 0 leaves a list out of the scores but keeps its ranks.
	got, _ := Fuse(lists(1, 0), 60, -1)
	if got[0].ID != 10 || got[2].ID != 30 || got[2].Score != 0 || got[2].Ranks[1] != 1 {
		t.Fatalf("weight 0: %+v", got)
	}
}

func TestFuseRejectsBadInput(t *testing.T) {
	if _, err := Fuse([]Ranking{{Name: "x", Weight: 1, IDs: []uint64{1, 1}}}, 60, 5); err == nil {
		t.Fatal("a list naming a document twice was accepted")
	}
	if _, err := Fuse([]Ranking{{Name: "x", Weight: -1}}, 60, 5); err == nil {
		t.Fatal("a negative weight was accepted")
	}
	if _, err := Fuse(nil, math.NaN(), 5); err == nil {
		t.Fatal("a NaN k0 was accepted")
	}
	if got, err := Fuse(nil, 60, 5); err != nil || len(got) != 0 {
		t.Fatalf("no lists: %v %v", got, err)
	}
}

// engine holds four articles. The query "cat" matches two of them by
// keyword; the query vector points at a third, which mentions no cat.
func engine(t *testing.T) *Engine {
	t.Helper()
	b := index.NewBuilder(analysis.Analyzer{})
	docs := []struct {
		id    uint64
		title string
		text  string
		vec   []float32
	}{
		{1, "Cats", "the cat sat on the cat mat", []float32{0.2, 1, 0, 0}},
		{2, "Dogs", "a dog and a cat", []float32{0, -1, 0, 0}},
		{3, "Felines", "lions tigers and other felines", []float32{0.1, 0.9, 0, 0.1}},
		{4, "Cars", "engines and wheels", []float32{0, 0, 0, 1}},
	}
	h, err := vector.NewHNSW(4, vector.HNSWConfig{M: 4, EfConstruction: 16, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if _, err := b.AddDocument(d.id, d.title, "https://x/"+d.title, d.text); err != nil {
			t.Fatal(err)
		}
		if err := h.Insert(int64(d.id), d.vec); err != nil {
			t.Fatal(err)
		}
	}
	x, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	e := New(search.NewSearcher(x), h)
	e.Depth = 3 // the whole corpus would otherwise be in every list
	return e
}

var catVector = []float32{0, 1, 0, 0}

func ids(hs []Hit) []uint64 {
	out := make([]uint64, len(hs))
	for i, h := range hs {
		out[i] = h.ID
	}
	return out
}

func TestModes(t *testing.T) {
	e := engine(t)
	bm, err := e.Search(ModeBM25, "cat", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids(bm), []uint64{1, 2}) || bm[0].BM25Rank != 1 || bm[0].Title != "Cats" {
		t.Fatalf("bm25: %+v", bm)
	}
	vec, err := e.Search(ModeVector, "cat", catVector, 2)
	if err != nil {
		t.Fatal(err)
	}
	// The vector list knows Felines is about cats; its title comes from the
	// keyword index, though no keyword matched.
	if !reflect.DeepEqual(ids(vec), []uint64{3, 1}) || vec[0].Title != "Felines" || vec[0].VectorRank != 1 {
		t.Fatalf("vector: %+v", vec)
	}
	hy, err := e.Search(ModeHybrid, "cat", catVector, 3)
	if err != nil {
		t.Fatal(err)
	}
	// Cats is in both lists (first and second), so it leads; Felines, first
	// in only the vector list, beats Dogs, second in only the BM25 list.
	if !reflect.DeepEqual(ids(hy), []uint64{1, 3, 2}) {
		t.Fatalf("hybrid order %v, want [1 3 2]", ids(hy))
	}
	if hy[0].BM25Rank != 1 || hy[0].VectorRank != 2 || hy[1].BM25Rank != 0 || hy[1].Similarity <= 0 {
		t.Fatalf("hybrid ranks: %+v", hy)
	}
	if !near(hy[0].Fused, 1.0/61+1.0/62) {
		t.Fatalf("Cats fused %v", hy[0].Fused)
	}
	// Weighting BM25 up puts Dogs ahead of Felines.
	e.BM25Weight = 2
	hy, _ = e.Search(ModeHybrid, "cat", catVector, 3)
	if !reflect.DeepEqual(ids(hy), []uint64{1, 2, 3}) {
		t.Fatalf("with bm25 weight 2: %v, want [1 2 3]", ids(hy))
	}
}

func TestModesThatNeedAVector(t *testing.T) {
	e := engine(t)
	for _, m := range []Mode{ModeVector, ModeHybrid} {
		if _, err := e.Search(m, "cat", nil, 3); !errors.Is(err, ErrNoVector) {
			t.Fatalf("%s without a vector: %v", m, err)
		}
	}
	if _, err := ParseMode("semantic"); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
	if m, err := ParseMode("hybrid"); err != nil || m != ModeHybrid {
		t.Fatalf("ParseMode(hybrid) = %v, %v", m, err)
	}
	if hs, err := e.Search(ModeHybrid, "cat", catVector, 0); err != nil || hs != nil {
		t.Fatalf("k = 0: %v %v", hs, err)
	}
}
