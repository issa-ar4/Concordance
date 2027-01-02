package hybrid

import (
	"errors"
	"fmt"

	"github.com/issa-ar4/concordance/search"
	"github.com/issa-ar4/concordance/vector"
)

// Mode picks which lists a search uses.
type Mode string

// The three modes the server and the evaluation offer.
const (
	ModeBM25   Mode = "bm25"
	ModeVector Mode = "vector"
	ModeHybrid Mode = "hybrid"
)

// ParseMode reads a mode name.
func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case ModeBM25, ModeVector, ModeHybrid:
		return m, nil
	}
	return "", fmt.Errorf("hybrid: mode must be bm25, vector or hybrid, got %q", s)
}

// Engine answers a query from the keyword index, the vector index, or both.
type Engine struct {
	Keywords *search.Searcher
	Vectors  *vector.HNSW
	// BM25Weight and VectorWeight scale each list's reciprocal ranks in
	// hybrid mode. Equal weights are the paper's plain fusion.
	BM25Weight, VectorWeight float64
	K0                       float64
	// Depth is how many results each list contributes in hybrid mode. A
	// document below that depth in both lists can't be returned, so it
	// should be well above k; 100 is a usual choice.
	Depth int
	// Ef is the HNSW search width; it is raised to Depth when below it.
	Ef int
}

// New returns an engine with equal weights and the usual settings.
func New(keywords *search.Searcher, vectors *vector.HNSW) *Engine {
	return &Engine{Keywords: keywords, Vectors: vectors, BM25Weight: 1, VectorWeight: 1, K0: DefaultK0, Depth: 100, Ef: 128}
}

// Hit is one result with what came from each side.
type Hit struct {
	search.Result
	// Fused is the fusion score in hybrid mode; in the single-list modes
	// it equals Score.
	Fused float64
	// BM25Rank and VectorRank are the ranks, from 1, in each list, or 0 if
	// the list didn't have the article (or wasn't searched).
	BM25Rank, VectorRank int
	// Similarity is the cosine similarity to the query, when the vector
	// list had the article.
	Similarity float32
}

// ErrNoVector means a mode that needs the query's vector was asked for
// without one.
var ErrNoVector = errors.New("hybrid: this mode needs the query's vector")

// Search returns the k best articles for the query in the given mode.
// queryVec is the query's embedding, from the same model as the article
// vectors; BM25 mode doesn't need it.
func (e *Engine) Search(mode Mode, query string, queryVec []float32, k int) ([]Hit, error) {
	if k <= 0 {
		return nil, nil
	}
	switch mode {
	case ModeBM25:
		rs, err := e.Keywords.Search(query, k)
		if err != nil {
			return nil, err
		}
		out := make([]Hit, len(rs))
		for i, r := range rs {
			out[i] = Hit{Result: r, Fused: r.Score, BM25Rank: i + 1}
		}
		return out, nil
	case ModeVector:
		vs, err := e.vectorHits(queryVec, k)
		if err != nil {
			return nil, err
		}
		out := make([]Hit, 0, len(vs))
		for i, v := range vs {
			h := Hit{VectorRank: i + 1, Similarity: v.Score, Fused: float64(v.Score)}
			h.Result = e.lookup(v.ID)
			h.Score = float64(v.Score)
			out = append(out, h)
		}
		return out, nil
	case ModeHybrid:
		return e.hybrid(query, queryVec, k)
	}
	return nil, fmt.Errorf("hybrid: unknown mode %q", mode)
}

func (e *Engine) vectorHits(queryVec []float32, n int) ([]vector.Result, error) {
	if queryVec == nil {
		return nil, ErrNoVector
	}
	if e.Vectors == nil {
		return nil, errors.New("hybrid: no vector index loaded")
	}
	return e.Vectors.Search(queryVec, n, max(e.Ef, n))
}

func (e *Engine) lookup(id int64) search.Result {
	if r, ok := e.Keywords.Lookup(uint64(id)); ok {
		return r
	}
	// A vector for an article the keyword index doesn't hold: show what we
	// have rather than drop it.
	return search.Result{ID: uint64(id)}
}

func (e *Engine) hybrid(query string, queryVec []float32, k int) ([]Hit, error) {
	depth := max(e.Depth, k)
	kw, err := e.Keywords.Search(query, depth)
	if err != nil {
		return nil, err
	}
	vs, err := e.vectorHits(queryVec, depth)
	if err != nil {
		return nil, err
	}
	kwIDs := make([]uint64, len(kw))
	byID := map[uint64]search.Result{}
	for i, r := range kw {
		kwIDs[i] = r.ID
		byID[r.ID] = r
	}
	vIDs := make([]uint64, len(vs))
	sim := map[uint64]float32{}
	for i, v := range vs {
		vIDs[i] = uint64(v.ID)
		sim[uint64(v.ID)] = v.Score
	}
	fused, err := Fuse([]Ranking{
		{Name: "bm25", Weight: e.BM25Weight, IDs: kwIDs},
		{Name: "vector", Weight: e.VectorWeight, IDs: vIDs},
	}, e.K0, k)
	if err != nil {
		return nil, err
	}
	out := make([]Hit, len(fused))
	for i, f := range fused {
		r, ok := byID[f.ID]
		if !ok {
			r = e.lookup(int64(f.ID))
		}
		out[i] = Hit{Result: r, Fused: f.Score, BM25Rank: f.Ranks[0], VectorRank: f.Ranks[1], Similarity: sim[f.ID]}
	}
	return out, nil
}
