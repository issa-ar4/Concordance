package index

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
)

// Posting is one document in a term's postings list.
type Posting struct {
	Doc       uint32   // the document's number in this index
	Positions []uint32 // token positions of the term, in increasing order
}

// Freq is how many times the term occurs in the document.
func (p Posting) Freq() int { return len(p.Positions) }

// ErrCorrupt is returned for postings bytes that don't decode to a valid list.
var ErrCorrupt = errors.New("index: corrupt postings")

// EncodePostings appends a postings list to buf in blocks of BlockSize:
//
//	varint count, varint blocks, varint first document (if count > 0)
//	skip table, one entry per block:
//	    varint last document (as a gap from the previous block's last)
//	    varint bytes of documents and frequencies, varint bytes of positions
//	    varint impacts, then each impact's frequency and length (below)
//	the blocks, back to back:
//	    document gaps minus one, bit-packed; frequencies minus one, bit-packed
//	    positions as varint gaps, document by document
//
// A document's gap is from the previous document in the list, and the first
// document is written once in the header so it doesn't widen block 0. A
// dense list of a common term packs into a few bits per document.
// The skip table lets a reader jump over whole blocks without decoding them.
// Its impacts give the highest BM25 score any document in the block can
// get. BM25 grows with frequency and falls with document length, so a
// posting can only score highest if no other posting in the block has both
// a frequency at least as high and a length at least as short. Those
// postings, as (frequency, length) pairs, are the block's impacts, usually
// a handful. Scoring each with the query's parameters and taking the best
// gives the block's exact maximum for any k1, b and average length, which
// is why Lucene stores the same thing. They are written by increasing
// frequency, which makes length increase too: the first frequency and
// length as they are, then each as a gap from the one before, minus one for
// frequency. Positions sit after each block's documents, so a query that
// doesn't need them never decodes them.
//
// length gives each document's length in tokens; nil records 0, which keeps
// the bounds valid but loose. Documents must be strictly increasing, every
// posting must have at least one position, and positions within a posting
// must be strictly increasing.
func EncodePostings(buf []byte, list []Posting, length func(doc uint32) uint32) ([]byte, error) {
	for i, p := range list {
		if i > 0 && p.Doc <= list[i-1].Doc {
			return nil, fmt.Errorf("index: doc %d after doc %d; postings must be in increasing order", p.Doc, list[i-1].Doc)
		}
		if len(p.Positions) == 0 {
			return nil, fmt.Errorf("index: doc %d has no positions", p.Doc)
		}
		for j := 1; j < len(p.Positions); j++ {
			if p.Positions[j] <= p.Positions[j-1] {
				return nil, fmt.Errorf("index: doc %d has position %d after %d", p.Doc, p.Positions[j], p.Positions[j-1])
			}
		}
	}
	nblocks := (len(list) + BlockSize - 1) / BlockSize
	buf = AppendUvarint(buf, uint64(len(list)))
	buf = AppendUvarint(buf, uint64(nblocks))
	if len(list) > 0 {
		buf = AppendUvarint(buf, uint64(list[0].Doc))
	}

	type block struct{ docs, pos []byte }
	blocks := make([]block, nblocks)
	gaps := make([]uint32, 0, BlockSize)
	freqs := make([]uint32, 0, BlockSize)
	impacts := make([]Impact, 0, BlockSize)
	prev := int64(-1)
	if len(list) > 0 {
		prev = int64(list[0].Doc) - 1
	}
	var prevLast int64
	for b := range blocks {
		part := list[b*BlockSize : min(len(list), (b+1)*BlockSize)]
		gaps, freqs = gaps[:0], freqs[:0]
		impacts = impacts[:0]
		var pos []byte
		for _, p := range part {
			gaps = append(gaps, uint32(int64(p.Doc)-prev-1))
			freqs = append(freqs, uint32(len(p.Positions)-1))
			prev = int64(p.Doc)
			im := Impact{Freq: uint32(len(p.Positions))}
			if length != nil {
				im.Len = length(p.Doc)
			}
			impacts = append(impacts, im)
			var prevPos uint32
			for j, x := range p.Positions {
				if j == 0 {
					pos = AppendUvarint(pos, uint64(x))
				} else {
					pos = AppendUvarint(pos, uint64(x-prevPos))
				}
				prevPos = x
			}
		}
		docs := appendPacked(nil, gaps)
		docs = appendPacked(docs, freqs)
		blocks[b] = block{docs, pos}
		last := int64(part[len(part)-1].Doc)
		if b == 0 {
			buf = AppendUvarint(buf, uint64(last))
		} else {
			buf = AppendUvarint(buf, uint64(last-prevLast))
		}
		prevLast = last
		buf = AppendUvarint(buf, uint64(len(docs)))
		buf = AppendUvarint(buf, uint64(len(pos)))
		front := frontier(impacts)
		buf = AppendUvarint(buf, uint64(len(front)))
		for i, im := range front {
			if i == 0 {
				buf = AppendUvarint(buf, uint64(im.Freq))
				buf = AppendUvarint(buf, uint64(im.Len))
			} else {
				buf = AppendUvarint(buf, uint64(im.Freq-front[i-1].Freq-1))
				buf = AppendUvarint(buf, uint64(im.Len-front[i-1].Len))
			}
		}
	}
	for _, b := range blocks {
		buf = append(buf, b.docs...)
		buf = append(buf, b.pos...)
	}
	return buf, nil
}

// Impact is a frequency and a document length that some posting in a block
// has, and that no other posting in the block beats on both.
type Impact struct {
	Freq uint32
	Len  uint32
}

// frontier returns the impacts among all of a block's postings, by
// increasing frequency. It reorders its argument.
func frontier(all []Impact) []Impact {
	slices.SortFunc(all, func(a, b Impact) int {
		if a.Freq != b.Freq {
			return cmp.Compare(b.Freq, a.Freq) // highest frequency first
		}
		return cmp.Compare(a.Len, b.Len)
	})
	var out []Impact
	for _, im := range all {
		// Going down in frequency, a posting is only worth keeping if it is
		// shorter than every one kept so far.
		if len(out) == 0 || im.Len < out[len(out)-1].Len {
			out = append(out, im)
		}
	}
	slices.Reverse(out)
	return out
}

// skip is one block's entry in the skip table, with offsets resolved.
type skip struct {
	last           uint32
	docOff, docLen int
	posOff, posLen int
	maxFreq        uint32
	impOff, impN   int // the block's impacts in PostingsReader.impacts
	first          int // index in the list of the block's first posting
}

// PostingsReader walks an encoded postings list one document at a time,
// decoding one block of documents and frequencies when it enters it and
// positions only when asked.
type PostingsReader struct {
	skips   []skip
	impacts []Impact
	body    []byte
	count   int
	first   uint32 // the first document in the list

	block int // the block whose documents are in docs, or -1
	n     int // postings in that block
	i     int // the current posting within the block
	docs  [BlockSize]uint32
	freqs [BlockSize]uint32

	shallow int // the block BlockMax last looked at; never behind block

	// Positions of the current block are read in order: posAt is the
	// posting whose positions start at posOff.
	posAt, posOff int
	positions     []uint32
	decoded       bool

	started bool
	done    bool
	err     error
}

// NewPostingsReader reads the list in data, which must hold exactly one.
func NewPostingsReader(data []byte) (*PostingsReader, error) {
	r := &PostingsReader{block: -1}
	count, n, err := Uvarint(data)
	if err != nil {
		return nil, fmt.Errorf("%w: count: %w", ErrCorrupt, err)
	}
	data = data[n:]
	nblocks, n, err := Uvarint(data)
	if err != nil {
		return nil, fmt.Errorf("%w: block count: %w", ErrCorrupt, err)
	}
	data = data[n:]
	if want := (count + BlockSize - 1) / BlockSize; nblocks != want || count > uint64(len(data)) {
		return nil, fmt.Errorf("%w: %d postings in %d blocks", ErrCorrupt, count, nblocks)
	}
	r.count = int(count)
	if count > 0 {
		first, n, err := Uvarint(data)
		if err != nil || first > math.MaxUint32 {
			return nil, fmt.Errorf("%w: first document", ErrCorrupt)
		}
		r.first = uint32(first)
		data = data[n:]
	}
	r.skips = make([]skip, nblocks)
	var last uint64
	read := func() (uint64, error) {
		x, n, err := Uvarint(data)
		if err != nil {
			return 0, fmt.Errorf("%w: skip table: %w", ErrCorrupt, err)
		}
		data = data[n:]
		return x, nil
	}
	for b := range r.skips {
		var fields [4]uint64
		for f := range fields {
			x, err := read()
			if err != nil {
				return nil, err
			}
			fields[f] = x
		}
		if b > 0 && fields[0] == 0 {
			return nil, fmt.Errorf("%w: block %d ends where block %d does", ErrCorrupt, b, b-1)
		}
		last += fields[0]
		n := min(BlockSize, r.count-b*BlockSize)
		if last > math.MaxUint32 || fields[3] == 0 || fields[3] > uint64(n) {
			return nil, fmt.Errorf("%w: skip entry %d out of range", ErrCorrupt, b)
		}
		s := skip{
			last: uint32(last), docLen: int(min(fields[1], math.MaxInt32)), posLen: int(min(fields[2], math.MaxInt32)),
			impOff: len(r.impacts), impN: int(fields[3]), first: b * BlockSize,
		}
		var prev Impact
		for i := 0; i < s.impN; i++ {
			f, err := read()
			if err != nil {
				return nil, err
			}
			l, err := read()
			if err != nil {
				return nil, err
			}
			var im Impact
			if i == 0 {
				if f == 0 || f > math.MaxUint32 || l > math.MaxUint32 {
					return nil, fmt.Errorf("%w: impact out of range in block %d", ErrCorrupt, b)
				}
				im = Impact{uint32(f), uint32(l)}
			} else {
				nf, nl := uint64(prev.Freq)+f+1, uint64(prev.Len)+l
				if nf > math.MaxUint32 || nl > math.MaxUint32 || l == 0 {
					return nil, fmt.Errorf("%w: impacts out of order in block %d", ErrCorrupt, b)
				}
				im = Impact{uint32(nf), uint32(nl)}
			}
			r.impacts = append(r.impacts, im)
			prev = im
		}
		s.maxFreq = prev.Freq
		r.skips[b] = s
	}
	off := 0
	for b := range r.skips {
		s := &r.skips[b]
		s.docOff = off
		s.posOff = off + s.docLen
		off = s.posOff + s.posLen
		if s.docLen > len(data) || off > len(data) || off < 0 {
			return nil, fmt.Errorf("%w: block %d runs past the list", ErrCorrupt, b)
		}
	}
	if off != len(data) {
		return nil, fmt.Errorf("%w: %d bytes after the last block", ErrCorrupt, len(data)-off)
	}
	r.body = data
	return r, nil
}

// Len is the number of postings in the list.
func (r *PostingsReader) Len() int { return r.count }

// Next moves to the next document and reports whether there was one. After
// it returns false, Err says whether the list ended cleanly.
func (r *PostingsReader) Next() bool {
	if r.done || r.err != nil {
		r.done = true
		return false
	}
	if r.started && r.i+1 < r.n {
		r.i++
		r.decoded = false
		return true
	}
	if !r.load(r.block + 1) {
		r.done = true
		return false
	}
	return true
}

// load decodes block b's documents and frequencies and moves to its first
// posting.
func (r *PostingsReader) load(b int) bool {
	if b >= len(r.skips) {
		return false
	}
	s := r.skips[b]
	n := min(BlockSize, r.count-s.first)
	data := r.body[s.docOff : s.docOff+s.docLen]
	used, err := unpack(data, r.docs[:n])
	if err == nil {
		var more int
		more, err = unpack(data[used:], r.freqs[:n])
		used += more
	}
	if err == nil && used != len(data) {
		err = fmt.Errorf("%w: block %d has %d stray bytes", ErrCorrupt, b, len(data)-used)
	}
	if err != nil {
		r.err = err
		return false
	}
	prev := int64(r.first) - 1
	if b > 0 {
		prev = int64(r.skips[b-1].last)
	}
	for i := 0; i < n; i++ {
		d := prev + 1 + int64(r.docs[i])
		if d > int64(s.last) {
			r.err = fmt.Errorf("%w: block %d runs past its last document", ErrCorrupt, b)
			return false
		}
		r.docs[i] = uint32(d)
		r.freqs[i]++
		if r.freqs[i] == 0 || r.freqs[i] > s.maxFreq {
			r.err = fmt.Errorf("%w: frequency above the block's maximum in block %d", ErrCorrupt, b)
			return false
		}
		prev = d
	}
	if r.docs[n-1] != s.last {
		r.err = fmt.Errorf("%w: block %d ends at %d, skip table says %d", ErrCorrupt, b, r.docs[n-1], s.last)
		return false
	}
	r.block, r.n, r.i = b, n, 0
	r.shallow = max(r.shallow, b)
	r.posAt, r.posOff = 0, s.posOff
	r.decoded = false
	r.started = true
	return true
}

// Done reports whether the reader has gone past its last posting, or
// stopped on an error.
func (r *PostingsReader) Done() bool { return r.done }

// Doc is the current document's number.
func (r *PostingsReader) Doc() uint32 { return r.docs[r.i] }

// Freq is how many times the term occurs in the current document.
func (r *PostingsReader) Freq() int { return int(r.freqs[r.i]) }

// Positions returns the current document's positions, decoding them on the
// first call for this document. The slice is reused by the next call to
// Next. If the positions are corrupt it returns nil and Err reports why.
func (r *PostingsReader) Positions() []uint32 {
	if r.decoded {
		return r.positions
	}
	s := r.skips[r.block]
	end := s.posOff + s.posLen
	// Skip the positions of earlier postings in the block, then read ours.
	for ; r.posAt <= r.i; r.posAt++ {
		keep := r.posAt == r.i
		if keep {
			r.positions = r.positions[:0]
		}
		var pos uint64
		for j := 0; j < int(r.freqs[r.posAt]); j++ {
			gap, n, err := Uvarint(r.body[r.posOff:end])
			if err != nil || j > 0 && gap == 0 || pos+gap > math.MaxUint32 {
				r.err = fmt.Errorf("%w: bad position gap in doc %d", ErrCorrupt, r.docs[r.posAt])
				r.positions = nil
				return nil
			}
			r.posOff += n
			pos += gap
			if keep {
				r.positions = append(r.positions, uint32(pos))
			}
		}
	}
	if r.i == r.n-1 && r.posOff != end {
		r.err = fmt.Errorf("%w: block %d has stray position bytes", ErrCorrupt, r.block)
		r.positions = nil
		return nil
	}
	r.decoded = true
	return r.positions
}

// Advance moves to the first document at or after target and reports
// whether there is one. It never moves backwards. Whole blocks that end
// before target are skipped without being decoded.
func (r *PostingsReader) Advance(target uint32) bool {
	if r.err != nil || r.done {
		return false
	}
	if r.started && r.Doc() >= target {
		return true
	}
	b := max(r.block, 0)
	for b < len(r.skips) && r.skips[b].last < target {
		b++
	}
	if b >= len(r.skips) {
		r.done = true
		return false
	}
	if b != r.block {
		if !r.load(b) {
			r.done = true
			return false
		}
	}
	for r.i < r.n && r.docs[r.i] < target {
		r.i++
	}
	r.decoded = false
	return true
}

// BlockMax describes the block that holds, or would hold, target: the last
// document in it and its impacts, the (frequency, length) pairs among which
// its best-scoring posting is found. ok is false if target is past the end
// of the list. The slice belongs to the reader and must not be changed. It looks only at the skip
// table and never moves the reader, so it costs nothing to ask about a
// document the reader may never visit. Calls with increasing targets are
// cheapest, since each starts where the last one stopped.
func (r *PostingsReader) BlockMax(target uint32) (last uint32, impacts []Impact, ok bool) {
	b := max(r.block, 0)
	if r.shallow > b && r.skips[r.shallow-1].last < target {
		b = r.shallow // start where the last call left off
	}
	for b < len(r.skips) && r.skips[b].last < target {
		b++
	}
	r.shallow = b
	if b >= len(r.skips) {
		return 0, nil, false
	}
	s := r.skips[b]
	return s.last, r.impacts[s.impOff : s.impOff+s.impN], true
}

// Err is the decoding error that stopped the reader, if any.
func (r *PostingsReader) Err() error { return r.err }

// DecodePostings decodes a whole list.
func DecodePostings(data []byte) ([]Posting, error) {
	r, err := NewPostingsReader(data)
	if err != nil {
		return nil, err
	}
	list := make([]Posting, 0, r.Len())
	for r.Next() {
		positions := r.Positions()
		if positions == nil {
			return nil, r.Err()
		}
		list = append(list, Posting{Doc: r.Doc(), Positions: append([]uint32(nil), positions...)})
	}
	if r.Err() != nil {
		return nil, r.Err()
	}
	if len(list) != r.count {
		return nil, fmt.Errorf("%w: read %d of %d postings", ErrCorrupt, len(list), r.count)
	}
	return list, nil
}
