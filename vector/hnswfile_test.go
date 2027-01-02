package vector

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"path/filepath"
	"reflect"
	"testing"
)

// recallAgainst is the share of want's top k, computed elsewhere, that got
// found.
func recallAgainst(t testing.TB, got *HNSW, exact *HNSW, queries [][]float32, k, ef int) float64 {
	t.Helper()
	hit, total := 0, 0
	for _, q := range queries {
		res, err := got.Search(q, k, ef)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := exact.Exact(q, k)
		in := map[int64]bool{}
		for _, r := range res {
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

func roundTrip(t *testing.T, h *HNSW) *HNSW {
	t.Helper()
	back, err := DecodeHNSW(h.Encode())
	if err != nil {
		t.Fatal(err)
	}
	return back
}

func TestSavedIndexSearchesTheSame(t *testing.T) {
	h := build(t, clustered(2000, 24, 10, 11), DefaultHNSWConfig)
	path := filepath.Join(t.TempDir(), "index.hnsw")
	if err := SaveHNSW(path, h); err != nil {
		t.Fatal(err)
	}
	back, err := LoadHNSW(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Len() != h.Len() || back.Dim() != h.Dim() {
		t.Fatalf("loaded %d x %d, saved %d x %d", back.Len(), back.Dim(), h.Len(), h.Dim())
	}
	for _, q := range clustered(50, 24, 10, 12) {
		a, _ := h.Search(q, 10, 50)
		b, _ := back.Search(q, 10, 50)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("loaded index answered %v, saved one %v", b, a)
		}
	}
	if !bytes.Equal(back.Encode(), h.Encode()) {
		t.Fatal("encoding the loaded index gave different bytes")
	}
	// A loaded index takes more vectors, and finds them.
	extra := clustered(20, 24, 10, 13)
	for i, v := range extra {
		if err := back.Insert(int64(1_000_000+i), v); err != nil {
			t.Fatal(err)
		}
	}
	for i, v := range extra {
		res, _ := back.Search(v, 1, 50)
		if len(res) != 1 || res[0].ID != int64(1_000_000+i) {
			t.Fatalf("inserted vector %d not found after the load: %v", i, res)
		}
	}
	if err := back.Insert(h.ids[0], extra[0]); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("a loaded index took a duplicate id: %v", err)
	}
}

func TestEmptyIndexRoundTrips(t *testing.T) {
	h, _ := NewHNSW(4, DefaultHNSWConfig)
	back := roundTrip(t, h)
	if back.Len() != 0 {
		t.Fatal("an empty index came back with nodes")
	}
	if res, err := back.Search([]float32{1, 0, 0, 0}, 3, 10); err != nil || len(res) != 0 {
		t.Fatalf("search on a loaded empty index: %v %v", res, err)
	}
}

// resum recomputes the checksum after a deliberate edit, so the edit
// reaches the structural checks.
func resum(b []byte) []byte {
	out := append([]byte(nil), b...)
	body := out[:len(out)-4]
	binary.LittleEndian.PutUint32(out[len(out)-4:], crc32.ChecksumIEEE(body))
	return out
}

func TestDamagedIndexFilesAreRejected(t *testing.T) {
	h := build(t, clustered(50, 4, 2, 14), HNSWConfig{M: 4, EfConstruction: 16, Seed: 3})
	good := h.Encode()
	header := len(HNSWMagic) + 4*6 + 8 + 4*3
	firstLinks := header + 8 + 4 + 4*4 // node 0: id, level, vector
	cases := map[string][]byte{
		"flipped byte": func() []byte { b := append([]byte(nil), good...); b[header+3] ^= 1; return b }(),
		"truncated":    good[:len(good)/2],
		"bad magic":    resum(append([]byte("CONCHNSX"), good[8:]...)),
		"link out of range": func() []byte {
			b := append([]byte(nil), good...)
			binary.LittleEndian.PutUint32(b[firstLinks+4:], 9999) // node 0's first layer-0 link
			return resum(b)
		}(),
		"trailing bytes": resum(append(append([]byte(nil), good[:len(good)-4]...), 0, 0, 0, 0, 0)),
	}
	for name, b := range cases {
		if _, err := DecodeHNSW(b); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v, want a corrupt-file error", name, err)
		}
	}
}

func TestQuantizerErrorIsHalfAStep(t *testing.T) {
	vecs := clustered(500, 16, 4, 21)
	flat := make([]float32, 0, 500*16)
	for _, v := range vecs {
		flat = append(flat, v...)
	}
	q, err := TrainQuantizer(flat, 16)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vecs {
		back := q.Decode(q.Encode(v))
		for d := range v {
			if math.Abs(float64(back[d]-v[d])) > float64(q.Scale[d])/2+1e-6 {
				t.Fatalf("dimension %d: %v came back as %v, more than half a step (%v) off", d, v[d], back[d], q.Scale[d])
			}
		}
	}
	// Values outside the trained range clamp to its ends; a constant
	// dimension decodes to its constant.
	c, _ := TrainQuantizer([]float32{0, 5, 1, 5}, 2)
	if got := c.Decode(c.Encode([]float32{9, 5})); got[0] != 1 || got[1] != 5 {
		t.Fatalf("clamped and constant dimensions decoded as %v", got)
	}
	if _, err := TrainQuantizer([]float32{1, 2, 3}, 2); err == nil {
		t.Fatal("trained on a ragged slice")
	}
}

// An int8 index keeps recall near the float index's while its vectors take
// a quarter of the memory, and it saves and loads like any other.
func TestQuantizedIndexKeepsRecall(t *testing.T) {
	vecs := clustered(4000, 64, 20, 31)
	exact := build(t, vecs, DefaultHNSWConfig)
	quant := roundTrip(t, exact)
	if err := quant.Quantize(); err != nil {
		t.Fatal(err)
	}
	if err := quant.Quantize(); err == nil {
		t.Fatal("quantized twice")
	}
	queries := clustered(200, 64, 20, 32)
	float := recallAgainst(t, exact, exact, queries, 10, 100)
	int8s := recallAgainst(t, quant, exact, queries, 10, 100)
	ratio := float64(quant.VectorBytes()) / float64(exact.VectorBytes())
	t.Logf("recall@10 at ef=100: float %.3f, int8 %.3f; vector memory %.2fx", float, int8s, ratio)
	if int8s < 0.93 || int8s < float-0.05 {
		t.Fatalf("int8 recall %.3f, float %.3f", int8s, float)
	}
	if ratio > 0.27 {
		t.Fatalf("int8 vectors take %.2f of the float memory, want about a quarter", ratio)
	}
	back := roundTrip(t, quant)
	if !back.Quantized() {
		t.Fatal("the loaded index lost its quantization")
	}
	for _, q := range queries[:20] {
		a, _ := quant.Search(q, 10, 100)
		b, _ := back.Search(q, 10, 100)
		if !reflect.DeepEqual(a, b) {
			t.Fatal("the loaded int8 index answers differently")
		}
	}
	// Inserts after quantizing are encoded too and can be found.
	extra := clustered(10, 64, 20, 33)
	for i, v := range extra {
		if err := back.Insert(int64(2_000_000+i), v); err != nil {
			t.Fatal(err)
		}
		if res, _ := back.Search(v, 1, 100); len(res) != 1 || res[0].ID != int64(2_000_000+i) {
			t.Fatalf("vector inserted after quantizing not found: %v", res)
		}
	}
	empty, _ := NewHNSW(4, DefaultHNSWConfig)
	if err := empty.Quantize(); err == nil {
		t.Fatal("quantized an empty index")
	}
}
