// Package vector holds embedding vectors and, in later steps, the HNSW
// index built over them.
//
// Vectors come from scripts/embed.py, which embeds each article's title
// and first paragraph and writes them to one vector file. This file defines
// that format and reads and writes it.
package vector

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
)

// The vector file layout, all integers little-endian:
//
//	magic    8 bytes  "CONCVEC\x00"
//	version  uint32   1
//	dim      uint32   numbers per vector
//	model    uint16 length, then that many bytes of UTF-8
//	records  count x (int64 doc ID, dim x float32)
//	count    uint64
//	crc      uint32   CRC-32 (IEEE) of every byte before it
//
// The count comes last so the Python writer can stream records without
// knowing how many there will be. The checksum is IEEE CRC-32 rather than
// the Castagnoli one segments use, because that is the one Python's zlib
// computes.
const (
	Magic   = "CONCVEC\x00"
	Version = 1
	// MaxDim bounds the dimension a file may declare, so a damaged header
	// can't make a reader allocate absurd amounts of memory.
	MaxDim = 4096
)

const (
	headerFixed = len(Magic) + 4 + 4 + 2
	footerSize  = 8 + 4
)

// ErrCorrupt is wrapped by every error about a file's contents.
var ErrCorrupt = errors.New("vector: corrupt file")

// File is one vector file in memory. Vectors holds Dim numbers per document,
// in the order of IDs.
type File struct {
	Model   string
	Dim     int
	IDs     []int64
	Vectors []float32
}

// Len is the number of documents.
func (f *File) Len() int { return len(f.IDs) }

// Vector returns document i's vector, sharing memory with the file.
func (f *File) Vector(i int) []float32 { return f.Vectors[i*f.Dim : (i+1)*f.Dim] }

// Add appends one document's vector.
func (f *File) Add(id int64, vec []float32) error {
	if len(vec) != f.Dim {
		return fmt.Errorf("vector: doc %d has %d numbers, want %d", id, len(vec), f.Dim)
	}
	f.IDs = append(f.IDs, id)
	f.Vectors = append(f.Vectors, vec...)
	return nil
}

func corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorrupt, fmt.Sprintf(format, args...))
}

// Encode returns the file's bytes. The same File always encodes to the same
// bytes, and the Python writer produces those bytes too.
func (f *File) Encode() ([]byte, error) {
	if f.Dim <= 0 || f.Dim > MaxDim {
		return nil, fmt.Errorf("vector: dimension %d out of range", f.Dim)
	}
	if len(f.Vectors) != len(f.IDs)*f.Dim {
		return nil, fmt.Errorf("vector: %d numbers for %d documents of %d", len(f.Vectors), len(f.IDs), f.Dim)
	}
	if len(f.Model) > math.MaxUint16 {
		return nil, errors.New("vector: model name too long")
	}
	var b bytes.Buffer
	b.Grow(headerFixed + len(f.Model) + len(f.IDs)*(8+4*f.Dim) + footerSize)
	b.WriteString(Magic)
	le := binary.LittleEndian
	b.Write(le.AppendUint32(nil, Version))
	b.Write(le.AppendUint32(nil, uint32(f.Dim)))
	b.Write(le.AppendUint16(nil, uint16(len(f.Model))))
	b.WriteString(f.Model)
	rec := make([]byte, 8+4*f.Dim)
	for i, id := range f.IDs {
		le.PutUint64(rec, uint64(id))
		for j, v := range f.Vector(i) {
			le.PutUint32(rec[8+4*j:], math.Float32bits(v))
		}
		b.Write(rec)
	}
	b.Write(le.AppendUint64(nil, uint64(len(f.IDs))))
	b.Write(le.AppendUint32(nil, crc32.ChecksumIEEE(b.Bytes())))
	return b.Bytes(), nil
}

// Decode parses a vector file. It checks the checksum before anything else,
// then that the sizes add up, that no document appears twice and that every
// number is finite.
func Decode(b []byte) (*File, error) {
	le := binary.LittleEndian
	if len(b) < headerFixed+footerSize {
		return nil, corrupt("%d bytes is too short", len(b))
	}
	body := len(b) - 4
	if got, want := crc32.ChecksumIEEE(b[:body]), le.Uint32(b[body:]); got != want {
		return nil, corrupt("checksum %08x, file says %08x", got, want)
	}
	if string(b[:len(Magic)]) != Magic {
		return nil, corrupt("not a vector file")
	}
	if v := le.Uint32(b[8:]); v != Version {
		return nil, corrupt("version %d, this reader knows %d", v, Version)
	}
	dim := int(le.Uint32(b[12:]))
	if dim <= 0 || dim > MaxDim {
		return nil, corrupt("dimension %d out of range", dim)
	}
	nameLen := int(le.Uint16(b[16:]))
	start := headerFixed + nameLen
	end := len(b) - footerSize
	if start > end {
		return nil, corrupt("model name runs past the end")
	}
	count := le.Uint64(b[end:])
	recSize := uint64(8 + 4*dim)
	if uint64(end-start) != count*recSize || count > uint64(end-start) {
		return nil, corrupt("%d records of %d bytes don't fill %d bytes", count, recSize, end-start)
	}
	f := &File{
		Model:   string(b[headerFixed:start]),
		Dim:     dim,
		IDs:     make([]int64, count),
		Vectors: make([]float32, int(count)*dim),
	}
	seen := make(map[int64]struct{}, count)
	p := start
	for i := range f.IDs {
		id := int64(le.Uint64(b[p:]))
		if _, dup := seen[id]; dup {
			return nil, corrupt("doc %d appears twice", id)
		}
		seen[id] = struct{}{}
		f.IDs[i] = id
		p += 8
		vec := f.Vector(i)
		for j := range vec {
			v := math.Float32frombits(le.Uint32(b[p:]))
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return nil, corrupt("doc %d has a non-finite number", id)
			}
			vec[j] = v
			p += 4
		}
	}
	return f, nil
}

// ReadFile loads a vector file.
func ReadFile(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f, err := Decode(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// WriteFile saves f at path. It writes a temporary file in the same
// directory, syncs it and renames it into place, so path holds either the
// old file or the complete new one.
func WriteFile(path string, f *File) error {
	b, err := f.Encode()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".vectors-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // fails harmlessly once renamed
	_, err = tmp.Write(b)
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

// Norm returns the Euclidean length of v.
func Norm(v []float32) float64 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	return math.Sqrt(s)
}
