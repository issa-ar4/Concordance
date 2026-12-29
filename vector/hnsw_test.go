package vector

import (
	"errors"
	"math"
	"math/rand"
	"sync"
	"testing"
)

// clustered makes n vectors of dim numbers around a few random centres, a
// rough stand-in for text embeddings, which bunch by topic.
func clustered(n, dim, centres int, seed int64) [][]float32 {
	r := rand.New(rand.NewSource(seed))
	cs := make([][]float32, centres)
	for i := range cs {
		cs[i] = make([]float32, dim)
		for j := range cs[i] {
			cs[i][j] = float32(r.NormFloat64())
		}
	}
	out := make([][]float32, n)
	for i := range out {
		c := cs[r.Intn(centres)]
		v := make([]float32, dim)
		for j := range v {
			v[j] = c[j] + float32(r.NormFloat64()*0.6)
		}
		out[i] = v
	}
	return out
}

func build(t testing.TB, vecs [][]float32, cfg HNSWConfig) *HNSW {
	t.Helper()
	h, err := NewHNSW(len(vecs[0]), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range vecs {
		if err := h.Insert(int64(i*7+3), v); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// recall is the share of the exact top k that the approximate search found.
func recall(t testing.TB, h *HNSW, queries [][]float32, k, ef int) float64 {
	t.Helper()
	hit, total := 0, 0
	for _, q := range queries {
		got, err := h.Search(q, k, ef)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := h.Exact(q, k)
		in := map[int64]bool{}
		for _, r := range got {
			in[r.ID] = true
		}
		for _, r := range want {
			if in[r.ID] {
				hit++
			}
		}
		total += len(want)
	}
	return float64(hit) / float64(total)
}

func TestRecallRisesWithEf(t *testing.T) {
	vecs := clustered(4000, 32, 20, 1)
	h := build(t, vecs, DefaultHNSWConfig)
	queries := clustered(200, 32, 20, 2)
	low, mid, high := recall(t, h, queries, 10, 10), recall(t, h, queries, 10, 64), recall(t, h, queries, 10, 256)
	t.Logf("recall@10: ef=10 %.3f, ef=64 %.3f, ef=256 %.3f", low, mid, high)
	if !(low <= mid && mid <= high) {
		t.Fatalf("recall didn't rise with ef: %.3f %.3f %.3f", low, mid, high)
	}
	if mid < 0.95 || high < 0.99 {
		t.Fatalf("recall too low: ef=64 %.3f, ef=256 %.3f", mid, high)
	}
}

func TestSmallIndexSearchIsExact(t *testing.T) {
	vecs := clustered(60, 8, 3, 3)
	h := build(t, vecs, HNSWConfig{M: 4, EfConstruction: 20, Seed: 2})
	for _, q := range clustered(20, 8, 3, 4) {
		got, _ := h.Search(q, 10, 100)
		want, _ := h.Exact(q, 10)
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("with ef above the index size, result %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	}
}

func TestGraphShape(t *testing.T) {
	cfg := HNSWConfig{M: 8, EfConstruction: 64, Seed: 5}
	h := build(t, clustered(3000, 16, 10, 5), cfg)
	upper := 0
	for n := range h.ids {
		if h.levels[n] > 0 {
			upper++
		}
		for layer, list := range h.links[n] {
			if len(list) > h.maxLinks(layer) {
				t.Fatalf("node %d has %d links on layer %d, limit %d", n, len(list), layer, h.maxLinks(layer))
			}
			seen := map[int32]bool{}
			for _, nb := range list {
				if nb == int32(n) || seen[nb] || h.levels[nb] < layer {
					t.Fatalf("node %d layer %d: bad link to %d", n, layer, nb)
				}
				seen[nb] = true
			}
		}
	}
	// A node reaches layer 1 with probability 1/M.
	if share := float64(upper) / float64(len(h.ids)); math.Abs(share-1.0/8) > 0.03 {
		t.Fatalf("%.3f of nodes above layer 0, want about %.3f", share, 1.0/8)
	}
	if h.levels[h.entry] != h.maxTier {
		t.Fatal("the entry point isn't on the top layer")
	}
	// Every node can be reached from the entry point on layer 0.
	seen := map[int32]bool{h.entry: true}
	queue := []int32{h.entry}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, nb := range h.links[n][0] {
			if !seen[nb] {
				seen[nb] = true
				queue = append(queue, nb)
			}
		}
	}
	if len(seen) != len(h.ids) {
		t.Fatalf("only %d of %d nodes reachable on layer 0", len(seen), len(h.ids))
	}
}

func TestSameSeedSameIndex(t *testing.T) {
	vecs := clustered(500, 16, 5, 6)
	a, b := build(t, vecs, DefaultHNSWConfig), build(t, vecs, DefaultHNSWConfig)
	for _, q := range clustered(30, 16, 5, 7) {
		ra, _ := a.Search(q, 10, 32)
		rb, _ := b.Search(q, 10, 32)
		for i := range ra {
			if ra[i] != rb[i] {
				t.Fatal("two builds from the same seed and order gave different results")
			}
		}
	}
}

func TestScoresAreCosineAndOrdered(t *testing.T) {
	h, _ := NewHNSW(2, DefaultHNSWConfig)
	_ = h.Insert(1, []float32{1, 0})
	_ = h.Insert(2, []float32{0, 5}) // length doesn't matter
	_ = h.Insert(3, []float32{-1, 0})
	got, err := h.Search([]float32{3, 3}, 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	s := float32(math.Sqrt(0.5))
	want := []Result{{1, s}, {2, s}, {3, -s}}
	for i := range want {
		if got[i].ID != want[i].ID || math.Abs(float64(got[i].Score-want[i].Score)) > 1e-6 {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}

func TestBadInputs(t *testing.T) {
	if _, err := NewHNSW(0, DefaultHNSWConfig); err == nil {
		t.Fatal("dimension 0 accepted")
	}
	if _, err := NewHNSW(4, HNSWConfig{M: 1, EfConstruction: 10}); err == nil {
		t.Fatal("M=1 accepted")
	}
	h, _ := NewHNSW(3, DefaultHNSWConfig)
	if got, err := h.Search([]float32{1, 0, 0}, 5, 10); err != nil || got != nil {
		t.Fatalf("empty index: %v %v", got, err)
	}
	_ = h.Insert(1, []float32{1, 0, 0})
	if err := h.Insert(1, []float32{0, 1, 0}); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("duplicate id: %v", err)
	}
	if err := h.Insert(2, []float32{1, 0}); err == nil {
		t.Fatal("wrong dimension accepted")
	}
	if err := h.Insert(3, []float32{0, 0, 0}); err == nil {
		t.Fatal("zero vector accepted")
	}
	if _, err := h.Search([]float32{0, 0, 0}, 1, 1); err == nil {
		t.Fatal("zero query accepted")
	}
	if got, _ := h.Search([]float32{1, 1, 0}, 5, 10); len(got) != 1 {
		t.Fatalf("k above the index size: %d results, want 1", len(got))
	}
	if h.Len() != 1 {
		t.Fatalf("Len = %d after refused inserts", h.Len())
	}
}

func TestBuildFromFile(t *testing.T) {
	f, err := ReadFile("testdata/mini.vec")
	if err != nil {
		t.Fatal(err)
	}
	h, err := BuildHNSW(f, DefaultHNSWConfig)
	if err != nil {
		t.Fatal(err)
	}
	// Each article's own vector finds itself first.
	for i, id := range f.IDs {
		got, _ := h.Search(f.Vector(i), 1, 10)
		if got[0].ID != id || math.Abs(float64(got[0].Score)-1) > 1e-5 {
			t.Fatalf("doc %d found %+v", id, got)
		}
	}
}

func TestSearchesRunWhileInserting(t *testing.T) {
	vecs := clustered(800, 16, 5, 8)
	h := build(t, vecs[:200], HNSWConfig{M: 8, EfConstruction: 40, Seed: 3})
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if _, err := h.Search(vecs[(g*37+i)%len(vecs)], 5, 20); err != nil {
					t.Error(err)
					return
				}
			}
		}(g)
	}
	for i := 200; i < len(vecs); i++ {
		if err := h.Insert(int64(i*7+3), vecs[i]); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	if h.Len() != len(vecs) {
		t.Fatalf("Len = %d", h.Len())
	}
}

func BenchmarkSearch(b *testing.B) {
	vecs := clustered(10000, 64, 50, 9)
	h := build(b, vecs, DefaultHNSWConfig)
	queries := clustered(256, 64, 50, 10)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = h.Search(queries[i%len(queries)], 10, 64)
	}
}
