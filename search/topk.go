package search

// Hit is one scored document.
type Hit struct {
	Doc   uint32
	Score float64
}

// better reports whether a ranks above b: higher score first, and on a tie
// the lower document number, so results are the same on every run.
func better(a, b Hit) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.Doc < b.Doc
}

// TopK keeps the best k hits seen so far in a binary min-heap whose root is
// the worst of them. A new hit only has to beat the root to get in, so most
// documents are turned away after one comparison, and the heap never holds
// more than k hits however many documents match.
type TopK struct {
	k    int
	heap []Hit
}

// NewTopK returns an empty collector for the best k hits.
func NewTopK(k int) *TopK {
	return &TopK{k: k, heap: make([]Hit, 0, max(k, 0))}
}

// Push offers a hit and reports whether it was kept.
func (t *TopK) Push(h Hit) bool {
	if t.k <= 0 {
		return false
	}
	if len(t.heap) < t.k {
		t.heap = append(t.heap, h)
		t.up(len(t.heap) - 1)
		return true
	}
	if !better(h, t.heap[0]) {
		return false
	}
	t.heap[0] = h
	t.down(0)
	return true
}

// Threshold is the score a hit must beat once the heap is full, and false
// while it isn't. WAND will use it to skip documents.
func (t *TopK) Threshold() (float64, bool) {
	if len(t.heap) < t.k || t.k == 0 {
		return 0, false
	}
	return t.heap[0].Score, true
}

// Len is the number of hits held.
func (t *TopK) Len() int { return len(t.heap) }

// Results empties the heap and returns its hits, best first.
func (t *TopK) Results() []Hit {
	out := make([]Hit, len(t.heap))
	for i := len(out) - 1; i >= 0; i-- {
		out[i] = t.heap[0]
		last := len(t.heap) - 1
		t.heap[0] = t.heap[last]
		t.heap = t.heap[:last]
		t.down(0)
	}
	return out
}

// worse is the heap order: the root is the hit every other hit beats.
func (t *TopK) worse(i, j int) bool { return better(t.heap[j], t.heap[i]) }

func (t *TopK) up(i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if !t.worse(i, parent) {
			return
		}
		t.heap[i], t.heap[parent] = t.heap[parent], t.heap[i]
		i = parent
	}
}

func (t *TopK) down(i int) {
	n := len(t.heap)
	for {
		smallest := i
		for _, c := range []int{2*i + 1, 2*i + 2} {
			if c < n && t.worse(c, smallest) {
				smallest = c
			}
		}
		if smallest == i {
			return
		}
		t.heap[i], t.heap[smallest] = t.heap[smallest], t.heap[i]
		i = smallest
	}
}
