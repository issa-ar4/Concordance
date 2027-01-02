package vector

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"sync"
)

// HNSW is a hierarchical navigable small world graph (Malkov and Yashunin,
// 2018) for approximate nearest-neighbour search by cosine similarity.
//
// Every vector is a node on layer 0, and each node also appears on a random
// number of layers above it, with exponentially fewer nodes per layer. Each
// layer is a graph in which a node links to up to M of its near neighbours
// (2M on layer 0). A search starts at the single entry point on the top
// layer, walks greedily towards the query on each layer, and uses where it
// ends up as the starting point one layer down. On layer 0 it keeps the ef
// best nodes found so far and expands them until none of their neighbours
// is closer than the worst of those ef, then returns the best k. Larger ef
// costs more distance computations and misses fewer true neighbours.
//
// Vectors are scaled to length 1 when added, and queries when searched, so
// the distance used inside is 1 minus the dot product and the score
// returned is the cosine similarity.
//
// Insert and Search may be called from many goroutines: inserts take an
// exclusive lock and searches a shared one.
type HNSW struct {
	cfg  HNSWConfig
	dim  int
	mult float64 // level multiplier, 1/ln(M)

	mu      sync.RWMutex
	rng     *rand.Rand
	ids     []int64
	byID    map[int64]int32
	vecs    []float32 // dim numbers per node, unless quantized
	quant   *Quantizer
	codes   []int8 // dim codes per node, once quantized
	levels  []int
	links   [][][]int32 // node -> layer -> neighbours
	entry   int32
	maxTier int
	visited sync.Pool
}

// HNSWConfig sets the graph's shape.
type HNSWConfig struct {
	// M is the number of links per node on the upper layers; layer 0 allows
	// 2M. 12 to 48 is usual; more links give better recall for more memory.
	M int
	// EfConstruction is the ef used to find each new node's neighbours.
	// Higher builds a better graph, slower.
	EfConstruction int
	Seed           int64
}

// DefaultHNSWConfig is a common starting point for embeddings of a few
// hundred dimensions.
var DefaultHNSWConfig = HNSWConfig{M: 16, EfConstruction: 200, Seed: 1}

// Result is one search hit.
type Result struct {
	ID    int64
	Score float32 // cosine similarity, higher is closer
}

// ErrDuplicateID is returned by Insert for an ID already in the index.
var ErrDuplicateID = errors.New("vector: id already in the index")

// NewHNSW returns an empty index for vectors of dim numbers.
func NewHNSW(dim int, cfg HNSWConfig) (*HNSW, error) {
	if dim <= 0 || dim > MaxDim {
		return nil, fmt.Errorf("vector: dimension %d out of range", dim)
	}
	if cfg.M < 2 || cfg.EfConstruction < 1 {
		return nil, fmt.Errorf("vector: need M >= 2 and EfConstruction >= 1, got %+v", cfg)
	}
	return &HNSW{
		cfg:   cfg,
		dim:   dim,
		mult:  1 / math.Log(float64(cfg.M)),
		rng:   rand.New(rand.NewSource(cfg.Seed)),
		byID:  map[int64]int32{},
		entry: -1,
	}, nil
}

// BuildHNSW indexes every vector in a file, in file order.
func BuildHNSW(f *File, cfg HNSWConfig) (*HNSW, error) {
	h, err := NewHNSW(f.Dim, cfg)
	if err != nil {
		return nil, err
	}
	for i, id := range f.IDs {
		if err := h.Insert(id, f.Vector(i)); err != nil {
			return nil, err
		}
	}
	return h, nil
}

// Len is the number of vectors indexed.
func (h *HNSW) Len() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.ids)
}

// Dim is the number of numbers per vector.
func (h *HNSW) Dim() int { return h.dim }

func (h *HNSW) vec(n int32) []float32 { return h.vecs[int(n)*h.dim : int(n+1)*h.dim] }

func (h *HNSW) code(n int32) []int8 { return h.codes[int(n)*h.dim : int(n+1)*h.dim] }

// query is a unit vector prepared for scoring against stored nodes. For a
// quantized index, the dot product with a node is
// sum q[d] * (offset[d] + scale[d] * code[d]), which is base plus the dot
// product of qs with the codes, so both are worked out once per query.
type query struct {
	v    []float32
	qs   []float32
	base float32
}

func (h *HNSW) prepare(v []float32) query {
	if h.quant == nil {
		return query{v: v}
	}
	qs := make([]float32, h.dim)
	var base float32
	for d, x := range v {
		qs[d] = x * h.quant.Scale[d]
		base += x * h.quant.Offset[d]
	}
	return query{v: v, qs: qs, base: base}
}

// nodeQuery is node n as a query, for distances between stored nodes.
func (h *HNSW) nodeQuery(n int32) query {
	if h.quant == nil {
		return query{v: h.vec(n)}
	}
	return h.prepare(h.quant.Decode(h.code(n)))
}

func dot(a, b []float32) float32 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

// unit returns v scaled to length 1, or an error for a zero or non-finite
// vector, which has no direction to compare.
func unit(v []float32) ([]float32, error) {
	n := Norm(v)
	if n == 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil, errors.New("vector: zero or non-finite vector")
	}
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(float64(x) / n)
	}
	return out, nil
}

func (h *HNSW) dist(q query, n int32) float32 {
	if h.quant == nil {
		return 1 - dot(q.v, h.vec(n))
	}
	return 1 - (q.base + dotCodes(q.qs, h.code(n)))
}

func (h *HNSW) maxLinks(layer int) int {
	if layer == 0 {
		return 2 * h.cfg.M
	}
	return h.cfg.M
}

// Insert adds one vector under id.
func (h *HNSW) Insert(id int64, v []float32) error {
	if len(v) != h.dim {
		return fmt.Errorf("vector: %d numbers, index holds %d", len(v), h.dim)
	}
	uv, err := unit(v)
	if err != nil {
		return fmt.Errorf("doc %d: %w", id, err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, dup := h.byID[id]; dup {
		return fmt.Errorf("%w: %d", ErrDuplicateID, id)
	}
	node := int32(len(h.ids))
	level := int(math.Floor(-math.Log(1-h.rng.Float64()) * h.mult))
	h.ids = append(h.ids, id)
	h.byID[id] = node
	if h.quant != nil {
		h.codes = append(h.codes, h.quant.Encode(uv)...)
	} else {
		h.vecs = append(h.vecs, uv...)
	}
	q := h.prepare(uv)
	h.levels = append(h.levels, level)
	h.links = append(h.links, make([][]int32, level+1))
	if h.entry < 0 {
		h.entry, h.maxTier = node, level
		return nil
	}

	ep := h.entry
	for layer := h.maxTier; layer > level; layer-- {
		ep = h.greedy(q, ep, layer)
	}
	vis := h.getVisited()
	defer h.putVisited(vis)
	eps := []candidate{{ep, h.dist(q, ep)}}
	for layer := min(level, h.maxTier); layer >= 0; layer-- {
		found := h.searchLayer(q, eps, h.cfg.EfConstruction, layer, vis)
		neighbours := h.selectNeighbours(found, h.cfg.M)
		h.links[node][layer] = idsOf(neighbours)
		for _, nb := range neighbours {
			h.link(nb.node, node, nb.dist, layer)
		}
		eps = found
	}
	if level > h.maxTier {
		h.entry, h.maxTier = node, level
	}
	return nil
}

// link adds a link from a to b on layer, pruning a's list with the same
// heuristic when it grows past the limit.
func (h *HNSW) link(a, b int32, d float32, layer int) {
	list := append(h.links[a][layer], b)
	if len(list) <= h.maxLinks(layer) {
		h.links[a][layer] = list
		return
	}
	cands := make([]candidate, len(list))
	aq := h.nodeQuery(a)
	for i, n := range list {
		if n == b {
			cands[i] = candidate{n, d}
		} else {
			cands[i] = candidate{n, h.dist(aq, n)}
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].less(cands[j]) })
	h.links[a][layer] = idsOf(h.selectNeighbours(cands, h.maxLinks(layer)))
}

// selectNeighbours is the paper's heuristic (its Algorithm 4): going from
// the closest candidate out, keep one only if it is closer to the new node
// than to every neighbour kept so far. That spreads the links in different
// directions instead of spending them all on one tight cluster, which keeps
// the graph connected across clusters. If the heuristic keeps fewer than m,
// the closest of the rest fill the list. cands must be sorted closest first.
func (h *HNSW) selectNeighbours(cands []candidate, m int) []candidate {
	if len(cands) <= m {
		return cands
	}
	kept := make([]candidate, 0, m)
	var rest []candidate
	for _, c := range cands {
		if len(kept) == m {
			break
		}
		cq := h.nodeQuery(c.node)
		ok := true
		for _, k := range kept {
			if h.dist(cq, k.node) < c.dist {
				ok = false
				break
			}
		}
		if ok {
			kept = append(kept, c)
		} else {
			rest = append(rest, c)
		}
	}
	for _, c := range rest {
		if len(kept) == m {
			break
		}
		kept = append(kept, c)
	}
	return kept
}

// greedy walks from ep to the closest node it can reach on one layer by
// always moving to a closer neighbour.
func (h *HNSW) greedy(q query, ep int32, layer int) int32 {
	best, bestD := ep, h.dist(q, ep)
	for changed := true; changed; {
		changed = false
		for _, n := range h.links[best][layer] {
			if d := h.dist(q, n); d < bestD {
				best, bestD, changed = n, d, true
			}
		}
	}
	return best
}

// searchLayer is the paper's Algorithm 2: best-first search on one layer
// from the entry points, keeping the ef closest nodes found. It returns
// them closest first.
func (h *HNSW) searchLayer(q query, eps []candidate, ef, layer int, vis *visitSet) []candidate {
	vis.reset(len(h.ids))
	frontier := &minHeap{}
	found := &maxHeap{}
	for _, e := range eps {
		vis.add(e.node)
		heap.Push(frontier, e)
		heap.Push(found, e)
		if found.Len() > ef {
			heap.Pop(found)
		}
	}
	for frontier.Len() > 0 {
		c := heap.Pop(frontier).(candidate)
		if found.Len() >= ef && c.dist > (*found)[0].dist {
			break // every node left is farther than the worst we keep
		}
		for _, n := range h.links[c.node][layer] {
			if !vis.add(n) {
				continue
			}
			d := h.dist(q, n)
			if found.Len() < ef || d < (*found)[0].dist {
				heap.Push(frontier, candidate{n, d})
				heap.Push(found, candidate{n, d})
				if found.Len() > ef {
					heap.Pop(found)
				}
			}
		}
	}
	out := make([]candidate, found.Len())
	for i := len(out) - 1; i >= 0; i-- {
		out[i] = heap.Pop(found).(candidate)
	}
	return out
}

// Search returns up to k nearest vectors to q, best first, keeping ef
// candidates on layer 0 (at least k).
func (h *HNSW) Search(q []float32, k, ef int) ([]Result, error) {
	if len(q) != h.dim {
		return nil, fmt.Errorf("vector: query has %d numbers, index holds %d", len(q), h.dim)
	}
	if k <= 0 {
		return nil, nil
	}
	uq, err := unit(q)
	if err != nil {
		return nil, err
	}
	ef = max(ef, k)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.entry < 0 {
		return nil, nil
	}
	pq := h.prepare(uq)
	ep := h.entry
	for layer := h.maxTier; layer > 0; layer-- {
		ep = h.greedy(pq, ep, layer)
	}
	vis := h.getVisited()
	defer h.putVisited(vis)
	found := h.searchLayer(pq, []candidate{{ep, h.dist(pq, ep)}}, ef, 0, vis)
	if len(found) > k {
		found = found[:k]
	}
	return h.results(found), nil
}

// Exact scores every vector and returns the k best: the answer Search
// approximates, for tests and recall measurements.
func (h *HNSW) Exact(q []float32, k int) ([]Result, error) {
	if len(q) != h.dim {
		return nil, fmt.Errorf("vector: query has %d numbers, index holds %d", len(q), h.dim)
	}
	uq, err := unit(q)
	if err != nil {
		return nil, err
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	pq := h.prepare(uq)
	all := make([]candidate, len(h.ids))
	for i := range all {
		all[i] = candidate{int32(i), h.dist(pq, int32(i))}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].less(all[j]) })
	if len(all) > k {
		all = all[:k]
	}
	return h.results(all), nil
}

func (h *HNSW) results(cs []candidate) []Result {
	out := make([]Result, len(cs))
	for i, c := range cs {
		out[i] = Result{ID: h.ids[c.node], Score: 1 - c.dist}
	}
	return out
}

// candidate is a node and its distance to the query. Ties are broken by
// node number so results don't depend on heap order.
type candidate struct {
	node int32
	dist float32
}

func (c candidate) less(o candidate) bool {
	if c.dist != o.dist {
		return c.dist < o.dist
	}
	return c.node < o.node
}

func idsOf(cs []candidate) []int32 {
	out := make([]int32, len(cs))
	for i, c := range cs {
		out[i] = c.node
	}
	return out
}

type minHeap []candidate

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i].less(h[j]) }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minHeap) Push(x any)        { *h = append(*h, x.(candidate)) }
func (h *minHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

type maxHeap []candidate

func (h maxHeap) Len() int           { return len(h) }
func (h maxHeap) Less(i, j int) bool { return h[j].less(h[i]) }
func (h maxHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *maxHeap) Push(x any)        { *h = append(*h, x.(candidate)) }
func (h *maxHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// visitSet marks nodes seen in one search. Clearing it is one counter
// increment: a node counts as visited only if its mark equals the current
// generation.
type visitSet struct {
	marks []uint32
	gen   uint32
}

func (v *visitSet) reset(n int) {
	if len(v.marks) < n {
		v.marks = append(v.marks, make([]uint32, n-len(v.marks))...)
	}
	v.gen++
	if v.gen == 0 { // wrapped: old marks could look current
		clear(v.marks)
		v.gen = 1
	}
}

// add marks n and reports whether it was new.
func (v *visitSet) add(n int32) bool {
	if v.marks[n] == v.gen {
		return false
	}
	v.marks[n] = v.gen
	return true
}

func (h *HNSW) getVisited() *visitSet {
	if v, ok := h.visited.Get().(*visitSet); ok {
		return v
	}
	return &visitSet{}
}

func (h *HNSW) putVisited(v *visitSet) { h.visited.Put(v) }
