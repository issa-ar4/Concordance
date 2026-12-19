package index

import (
	"errors"
	"fmt"
	"math"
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

// EncodePostings appends a postings list to buf in a compact form:
//
//	count
//	for each posting: docDelta freq posDelta...
//
// every number a varint. A document number is stored as the gap from the
// previous one (the first as a gap from 0), and each position as the gap
// from the previous position in the same document. Gaps are small for
// common terms, where most of the bytes go, so most fit in a single byte.
//
// Documents must be strictly increasing, every posting must have at least one
// position, and positions within a posting must be strictly increasing.
func EncodePostings(buf []byte, list []Posting) ([]byte, error) {
	buf = AppendUvarint(buf, uint64(len(list)))
	var prevDoc uint32
	for i, p := range list {
		if i > 0 && p.Doc <= prevDoc {
			return nil, fmt.Errorf("index: doc %d after doc %d; postings must be in increasing order", p.Doc, prevDoc)
		}
		if len(p.Positions) == 0 {
			return nil, fmt.Errorf("index: doc %d has no positions", p.Doc)
		}
		buf = AppendUvarint(buf, uint64(p.Doc-prevDoc))
		buf = AppendUvarint(buf, uint64(len(p.Positions)))
		var prevPos uint32
		for j, pos := range p.Positions {
			if j > 0 && pos <= prevPos {
				return nil, fmt.Errorf("index: doc %d has position %d after %d", p.Doc, pos, prevPos)
			}
			buf = AppendUvarint(buf, uint64(pos-prevPos))
			prevPos = pos
		}
		prevDoc = p.Doc
	}
	return buf, nil
}

// PostingsReader walks an encoded postings list one document at a time
// without decoding the rest, which is how queries will read it.
type PostingsReader struct {
	data      []byte
	remaining int
	doc       uint32
	started   bool
	positions []uint32
	err       error
}

// NewPostingsReader reads the list at the start of data.
func NewPostingsReader(data []byte) (*PostingsReader, error) {
	n, used, err := Uvarint(data)
	if err != nil {
		return nil, fmt.Errorf("%w: count: %w", ErrCorrupt, err)
	}
	// Each posting takes at least three bytes, so a count beyond that is a
	// corrupt header rather than a huge list.
	if n > uint64(len(data)-used)/3 {
		return nil, fmt.Errorf("%w: count %d doesn't fit in %d bytes", ErrCorrupt, n, len(data)-used)
	}
	return &PostingsReader{data: data[used:], remaining: int(n)}, nil
}

// Len is the number of postings in the list.
func (r *PostingsReader) Len() int { return r.remaining }

// Next moves to the next document and reports whether there was one. After
// it returns false, Err says whether the list ended cleanly.
func (r *PostingsReader) Next() bool {
	if r.err != nil || r.remaining == 0 {
		return false
	}
	delta, err := r.read()
	if err != nil {
		return false
	}
	if r.started && delta == 0 || uint64(r.doc)+delta > math.MaxUint32 {
		r.err = fmt.Errorf("%w: bad document gap %d after doc %d", ErrCorrupt, delta, r.doc)
		return false
	}
	freq, err := r.read()
	if err != nil {
		return false
	}
	if freq == 0 || freq > uint64(len(r.data)) {
		r.err = fmt.Errorf("%w: frequency %d", ErrCorrupt, freq)
		return false
	}
	r.doc += uint32(delta)
	r.started = true
	r.positions = r.positions[:0]
	var pos uint64
	for i := uint64(0); i < freq; i++ {
		gap, err := r.read()
		if err != nil {
			return false
		}
		if i > 0 && gap == 0 || pos+gap > math.MaxUint32 {
			r.err = fmt.Errorf("%w: bad position gap %d in doc %d", ErrCorrupt, gap, r.doc)
			return false
		}
		pos += gap
		r.positions = append(r.positions, uint32(pos))
	}
	r.remaining--
	return true
}

func (r *PostingsReader) read() (uint64, error) {
	x, n, err := Uvarint(r.data)
	if err != nil {
		r.err = fmt.Errorf("%w: %w", ErrCorrupt, err)
		return 0, r.err
	}
	r.data = r.data[n:]
	return x, nil
}

// Doc is the current document's number.
func (r *PostingsReader) Doc() uint32 { return r.doc }

// Positions are the term's positions in the current document. The slice is
// reused by the next call to Next.
func (r *PostingsReader) Positions() []uint32 { return r.positions }

// Freq is how often the term occurs in the current document.
func (r *PostingsReader) Freq() int { return len(r.positions) }

// Err is the decoding error that stopped Next, if any.
func (r *PostingsReader) Err() error { return r.err }

// DecodePostings decodes a whole list. Trailing bytes after the list are an
// error, since they mean the list's length and its contents disagree.
func DecodePostings(data []byte) ([]Posting, error) {
	r, err := NewPostingsReader(data)
	if err != nil {
		return nil, err
	}
	list := make([]Posting, 0, r.Len())
	for r.Next() {
		list = append(list, Posting{Doc: r.Doc(), Positions: append([]uint32(nil), r.Positions()...)})
	}
	if r.Err() != nil {
		return nil, r.Err()
	}
	if r.remaining != 0 || len(r.data) != 0 {
		return nil, fmt.Errorf("%w: %d postings and %d bytes left over", ErrCorrupt, r.remaining, len(r.data))
	}
	return list, nil
}
