package vector

import (
	"errors"
	"fmt"
	"math"
)

// Quantizer stores each number of a vector in one signed byte instead of
// four, with its own range per dimension: x is kept as the code c in
// [-128, 127] with x ≈ Offset[d] + Scale[d]*c. The range of dimension d is
// the smallest and largest value seen there in training, so each dimension
// uses all 256 codes however narrow its spread. Embedding dimensions vary a
// lot in spread, which is why one range for all of them would waste most
// of the codes on the narrow ones.
type Quantizer struct {
	Offset []float32
	Scale  []float32
}

// TrainQuantizer fits a quantizer to vectors, given as one flat slice of
// dim numbers each.
func TrainQuantizer(vectors []float32, dim int) (*Quantizer, error) {
	if dim <= 0 || len(vectors) == 0 || len(vectors)%dim != 0 {
		return nil, fmt.Errorf("vector: can't train a quantizer on %d numbers of dimension %d", len(vectors), dim)
	}
	lo := make([]float32, dim)
	hi := make([]float32, dim)
	for d := range lo {
		lo[d], hi[d] = float32(math.Inf(1)), float32(math.Inf(-1))
	}
	for i, x := range vectors {
		d := i % dim
		lo[d] = min(lo[d], x)
		hi[d] = max(hi[d], x)
	}
	q := &Quantizer{Offset: make([]float32, dim), Scale: make([]float32, dim)}
	for d := range lo {
		q.Scale[d] = (hi[d] - lo[d]) / 255
		q.Offset[d] = lo[d] + 128*q.Scale[d]
	}
	return q, nil
}

// Encode turns a vector into codes. Values outside the trained range are
// clamped to its ends.
func (q *Quantizer) Encode(v []float32) []int8 {
	out := make([]int8, len(v))
	for d, x := range v {
		if q.Scale[d] == 0 {
			continue // the dimension was constant in training
		}
		c := math.Round(float64((x - q.Offset[d]) / q.Scale[d]))
		out[d] = int8(max(-128, min(127, c)))
	}
	return out
}

// Decode turns codes back into the vector they approximate.
func (q *Quantizer) Decode(c []int8) []float32 {
	out := make([]float32, len(c))
	for d, x := range c {
		out[d] = q.Offset[d] + q.Scale[d]*float32(x)
	}
	return out
}

// dotCodes is the dot product of a float vector with codes.
func dotCodes(a []float32, c []int8) float32 {
	var s float32
	for i := range a {
		s += a[i] * float32(c[i])
	}
	return s
}

// Quantize replaces the index's vectors with int8 codes, a quarter of the
// memory, trained on the vectors it holds. Searches then score nodes from
// their codes, so scores are approximate too; later inserts are encoded
// with the same quantizer. It can only be done once, on a non-empty index.
func (h *HNSW) Quantize() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.quant != nil {
		return errors.New("vector: index is already quantized")
	}
	if len(h.ids) == 0 {
		return errors.New("vector: nothing to train the quantizer on")
	}
	q, err := TrainQuantizer(h.vecs, h.dim)
	if err != nil {
		return err
	}
	codes := make([]int8, 0, len(h.vecs))
	for n := range h.ids {
		codes = append(codes, q.Encode(h.vec(int32(n)))...)
	}
	h.quant, h.codes, h.vecs = q, codes, nil
	return nil
}

// Quantized reports whether the index holds int8 codes.
func (h *HNSW) Quantized() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.quant != nil
}

// VectorBytes is the memory the stored vectors take, in bytes.
func (h *HNSW) VectorBytes() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 4*len(h.vecs) + len(h.codes)
	if h.quant != nil {
		n += 8 * h.dim // the offsets and scales
	}
	return n
}
