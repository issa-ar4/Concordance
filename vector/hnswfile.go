package vector

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
	"math/rand"
	"os"
	"path/filepath"
)

// The index file layout, all integers little-endian:
//
//	magic     8 bytes  "CONCHNSW"
//	version   uint32   1
//	flags     uint32   bit 0: vectors are int8 codes
//	dim, M, efConstruction   uint32 each
//	seed      int64
//	count     uint32   nodes
//	entry     int32    entry point, -1 when empty
//	maxTier   uint32
//	quantizer dim x float32 offsets, then dim x float32 scales (quantized only)
//	nodes     count x (int64 id, uint32 level, dim x float32 or dim x int8,
//	          then for each layer 0..level: uint32 n, n x int32 neighbours)
//	crc       uint32   CRC-32 (IEEE) of every byte before it
//
// Saving the graph, rather than rebuilding it from the vector file, is the
// point: building takes minutes and loading takes well under a second.
const (
	HNSWMagic   = "CONCHNSW"
	HNSWVersion = 1
	flagInt8    = 1
	maxLevel    = 64 // far above any level a real graph reaches
)

// Encode returns the index's bytes. It holds a shared lock, so searches can
// go on while it runs.
func (h *HNSW) Encode() []byte {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var b bytes.Buffer
	le := binary.LittleEndian
	u32 := func(x uint32) { b.Write(le.AppendUint32(nil, x)) }
	f32 := func(x float32) { u32(math.Float32bits(x)) }
	b.WriteString(HNSWMagic)
	u32(HNSWVersion)
	var flags uint32
	if h.quant != nil {
		flags |= flagInt8
	}
	u32(flags)
	u32(uint32(h.dim))
	u32(uint32(h.cfg.M))
	u32(uint32(h.cfg.EfConstruction))
	b.Write(le.AppendUint64(nil, uint64(h.cfg.Seed)))
	u32(uint32(len(h.ids)))
	u32(uint32(h.entry))
	u32(uint32(h.maxTier))
	if h.quant != nil {
		for _, x := range h.quant.Offset {
			f32(x)
		}
		for _, x := range h.quant.Scale {
			f32(x)
		}
	}
	for n, id := range h.ids {
		b.Write(le.AppendUint64(nil, uint64(id)))
		u32(uint32(h.levels[n]))
		if h.quant != nil {
			for _, c := range h.code(int32(n)) {
				b.WriteByte(byte(c))
			}
		} else {
			for _, x := range h.vec(int32(n)) {
				f32(x)
			}
		}
		for _, list := range h.links[n] {
			u32(uint32(len(list)))
			for _, nb := range list {
				u32(uint32(nb))
			}
		}
	}
	u32(crc32.ChecksumIEEE(b.Bytes()))
	return b.Bytes()
}

// reader pulls little-endian fields off a byte slice and remembers the first
// time it ran out.
type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || n > len(r.b) {
		r.err = corrupt("index file ends early")
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (r *reader) u64() uint64 {
	if b := r.take(8); b != nil {
		return binary.LittleEndian.Uint64(b)
	}
	return 0
}

func (r *reader) f32() float32 { return math.Float32frombits(r.u32()) }

// DecodeHNSW rebuilds an index from Encode's bytes, checking the checksum
// and that every link points at a real node on a layer that node is on.
func DecodeHNSW(data []byte) (*HNSW, error) {
	if len(data) < len(HNSWMagic)+4 {
		return nil, corrupt("index file too short")
	}
	body, sum := data[:len(data)-4], binary.LittleEndian.Uint32(data[len(data)-4:])
	if crc32.ChecksumIEEE(body) != sum {
		return nil, corrupt("index checksum mismatch")
	}
	r := &reader{b: body}
	if string(r.take(len(HNSWMagic))) != HNSWMagic {
		return nil, corrupt("not an index file")
	}
	if v := r.u32(); v != HNSWVersion {
		return nil, corrupt("index version %d, this build reads %d", v, HNSWVersion)
	}
	flags := r.u32()
	dim, m, efc := int(r.u32()), int(r.u32()), int(r.u32())
	seed := int64(r.u64())
	count, entry, maxTier := int(r.u32()), int32(r.u32()), int(r.u32())
	if r.err != nil {
		return nil, r.err
	}
	if flags&^flagInt8 != 0 {
		return nil, corrupt("unknown index flags %#x", flags)
	}
	h, err := NewHNSW(dim, HNSWConfig{M: m, EfConstruction: efc, Seed: seed})
	if err != nil {
		return nil, corrupt("%v", err)
	}
	// Inserts after a load draw levels from a generator seeded by the seed
	// and the node count, so loading then inserting is repeatable.
	h.rng = rand.New(rand.NewSource(seed ^ int64(count)*0x5851F42D4C957F2D))
	quantized := flags&flagInt8 != 0
	perNode := 8 + 4 + 4*dim + 4 // the smallest a node can be
	if quantized {
		perNode = 8 + 4 + dim + 4
	}
	if count > len(body)/perNode || (count == 0) != (entry == -1) || maxTier > maxLevel {
		return nil, corrupt("index header doesn't match its size: %d nodes, entry %d, top layer %d", count, entry, maxTier)
	}
	if quantized {
		q := &Quantizer{Offset: make([]float32, dim), Scale: make([]float32, dim)}
		for d := range q.Offset {
			q.Offset[d] = r.f32()
		}
		for d := range q.Scale {
			q.Scale[d] = r.f32()
		}
		h.quant = q
		h.codes = make([]int8, 0, count*dim)
	} else {
		h.vecs = make([]float32, 0, count*dim)
	}
	h.ids = make([]int64, count)
	h.levels = make([]int, count)
	h.links = make([][][]int32, count)
	for n := 0; n < count && r.err == nil; n++ {
		id := int64(r.u64())
		if _, dup := h.byID[id]; dup {
			return nil, corrupt("id %d appears twice", id)
		}
		h.ids[n], h.byID[id] = id, int32(n)
		level := int(r.u32())
		if level > maxTier {
			return nil, corrupt("node %d is on layer %d, above the top layer %d", n, level, maxTier)
		}
		h.levels[n] = level
		if quantized {
			for _, c := range r.take(dim) {
				h.codes = append(h.codes, int8(c))
			}
		} else {
			for d := 0; d < dim; d++ {
				h.vecs = append(h.vecs, r.f32())
			}
		}
		h.links[n] = make([][]int32, level+1)
		for layer := range h.links[n] {
			k := int(r.u32())
			if k > h.maxLinks(layer) {
				return nil, corrupt("node %d has %d links on layer %d, more than %d", n, k, layer, h.maxLinks(layer))
			}
			list := make([]int32, k)
			for i := range list {
				list[i] = int32(r.u32())
			}
			h.links[n][layer] = list
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	if len(r.b) != 0 {
		return nil, corrupt("%d bytes after the last node", len(r.b))
	}
	for n, layers := range h.links {
		for layer, list := range layers {
			for _, nb := range list {
				if nb < 0 || int(nb) >= count || int(nb) == n || h.levels[nb] < layer {
					return nil, corrupt("node %d links to %d on layer %d, which isn't there", n, nb, layer)
				}
			}
		}
	}
	if count > 0 && (entry < 0 || int(entry) >= count || h.levels[entry] != maxTier) {
		return nil, corrupt("entry point %d isn't a node on the top layer", entry)
	}
	h.entry, h.maxTier = entry, maxTier
	return h, nil
}

// SaveHNSW writes the index to path through a temporary file that is synced
// and renamed into place, so path holds the old index or the whole new one.
func SaveHNSW(path string, h *HNSW) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hnsw-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // fails harmlessly once renamed
	_, err = tmp.Write(h.Encode())
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// LoadHNSW reads an index SaveHNSW wrote.
func LoadHNSW(path string) (*HNSW, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	h, err := DecodeHNSW(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return h, nil
}
