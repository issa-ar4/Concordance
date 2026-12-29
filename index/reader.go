package index

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
)

// Segment is a segment file opened through a memory map. The term
// dictionary, document IDs, lengths and stored fields are decoded into
// memory when it opens; the postings, which are most of the file, stay in
// the mapping and are paged in by the operating system as queries touch
// them. Opening still reads the whole file once to check its checksum.
type Segment struct {
	*Index
	Name  string
	unmap func() error
}

// OpenSegment maps and decodes the segment file at path.
func OpenSegment(path string) (*Segment, error) {
	data, unmap, err := mapFile(path)
	if err != nil {
		return nil, err
	}
	x, err := DecodeSegment(data)
	if err != nil {
		_ = unmap()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &Segment{Index: x, Name: filepath.Base(path), unmap: unmap}, nil
}

// Close releases the mapping. Nothing may read the segment's postings
// afterwards.
func (s *Segment) Close() error {
	if s.unmap == nil {
		return nil
	}
	err := s.unmap()
	s.unmap = nil
	return err
}

// segRef counts who is using an open segment: the reader while the segment
// is in its current set, plus each view that holds it.
type segRef struct {
	seg  *Segment
	refs int
}

// Reader serves searches from an index directory while a Writer may be
// changing it. Acquire returns a View of the segments live at that moment,
// which stays valid until released however the index changes; Refresh
// moves the reader to the newest manifest. A segment is unmapped only when
// the reader has moved past it and the last view holding it is released, so
// a merge that deletes a segment file never pulls it out from under a
// running query. (On Linux and macOS a deleted file's mapping stays
// readable until it is unmapped.)
type Reader struct {
	dir     string
	mu      sync.Mutex
	open    map[string]*segRef
	current []*segRef
	closed  bool
	// beforeOpen, if set, runs before each new segment is opened. Tests use
	// it to change the directory at that exact moment.
	beforeOpen func(name string)
}

// OpenReader opens every live segment of the index in dir.
func OpenReader(dir string) (*Reader, error) {
	r := &Reader{dir: dir, open: map[string]*segRef{}}
	if err := r.Refresh(); err != nil {
		return nil, err
	}
	return r, nil
}

// Refresh reads the manifest again and switches to its segments, opening
// new ones and reusing those already open. Views acquired earlier keep the
// segments they had.
//
// A writer may publish a newer manifest and delete a segment the one just
// read still listed, between the reading and the opening; that is how a
// merge retires its inputs. So when a listed segment turns out to be gone,
// Refresh reads the manifest again and, if it changed, starts over with the
// new one. A missing segment that the latest manifest still lists is an
// error.
func (r *Reader) Refresh() error {
	const attempts = 10
	for i := 1; ; i++ {
		m, err := readManifest(r.dir)
		if err != nil {
			return err
		}
		err = r.install(m)
		if err == nil || !errors.Is(err, fs.ErrNotExist) || i == attempts {
			return err
		}
		again, rerr := readManifest(r.dir)
		if rerr != nil {
			return rerr
		}
		if sameSegments(m, again) {
			return err
		}
	}
}

func sameSegments(a, b manifest) bool {
	if len(a.Segments) != len(b.Segments) {
		return false
	}
	for i := range a.Segments {
		if a.Segments[i] != b.Segments[i] {
			return false
		}
	}
	return true
}

// install switches the reader to the segments m lists.
func (r *Reader) install(m manifest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("index: reader is closed")
	}
	next := make([]*segRef, 0, len(m.Segments))
	var opened []*segRef
	for _, s := range m.Segments {
		ref, ok := r.open[s.Name]
		if !ok {
			if r.beforeOpen != nil {
				r.beforeOpen(s.Name)
			}
			seg, err := OpenSegment(filepath.Join(r.dir, s.Name))
			if err == nil && seg.Docs() != s.Docs {
				_ = seg.Close()
				err = fmt.Errorf("index: %s holds %d documents, manifest says %d", s.Name, seg.Docs(), s.Docs)
			}
			if err != nil {
				for _, o := range opened {
					_ = o.seg.Close()
				}
				return err
			}
			ref = &segRef{seg: seg}
			opened = append(opened, ref)
		}
		next = append(next, ref)
	}
	for _, ref := range opened {
		r.open[ref.seg.Name] = ref
	}
	for _, ref := range next {
		ref.refs++
	}
	old := r.current
	r.current = next
	for _, ref := range old {
		r.releaseLocked(ref)
	}
	return nil
}

func (r *Reader) releaseLocked(ref *segRef) {
	ref.refs--
	if ref.refs == 0 {
		_ = ref.seg.Close()
		delete(r.open, ref.seg.Name)
	}
}

// View is a fixed set of segments to search. Release it when done.
type View struct {
	r        *Reader
	refs     []*segRef
	Segments []*Index
}

// Acquire returns a view of the reader's current segments.
func (r *Reader) Acquire() *View {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := &View{r: r, refs: append([]*segRef(nil), r.current...)}
	for _, ref := range v.refs {
		ref.refs++
		v.Segments = append(v.Segments, ref.seg.Index)
	}
	return v
}

// Release lets the view's segments be closed once nothing else needs them.
// Releasing twice does nothing.
func (v *View) Release() {
	v.r.mu.Lock()
	defer v.r.mu.Unlock()
	for _, ref := range v.refs {
		v.r.releaseLocked(ref)
	}
	v.refs, v.Segments = nil, nil
}

// NumOpen reports how many segments the reader holds open, including
// ones only kept alive by views.
func (r *Reader) NumOpen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.open)
}

// Close drops the reader's own references. Segments still held by views
// close when those views are released.
func (r *Reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	for _, ref := range r.current {
		r.releaseLocked(ref)
	}
	r.current = nil
	return nil
}
