package index

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestOpenSegmentMatchesReadSegment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seg.cseg")
	if err := WriteSegment(path, buildDocs(t, randomDocs(40, 7), 0)); err != nil {
		t.Fatal(err)
	}
	inMemory, err := ReadSegment(path)
	if err != nil {
		t.Fatal(err)
	}
	seg, err := OpenSegment(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(EncodeSegment(seg.Index), EncodeSegment(inMemory)) || seg.Name != "seg.cseg" {
		t.Fatal("the mapped segment reads differently from the one loaded into memory")
	}
	if err := seg.Close(); err != nil {
		t.Fatal(err)
	}
	if err := seg.Close(); err != nil {
		t.Fatal("closing twice:", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.cseg")
	_ = os.WriteFile(bad, []byte("not a segment at all, not even close"), 0o644)
	if _, err := OpenSegment(bad); !errors.Is(err, ErrBadSegment) {
		t.Fatalf("bad file: err = %v", err)
	}
}

// totalDocs counts the documents in a view and checks a term's postings can
// be read from every segment.
func totalDocs(t *testing.T, v *View) int {
	t.Helper()
	n := 0
	for _, x := range v.Segments {
		n += x.Docs()
		for i := 0; i < x.Dictionary().Len(); i++ {
			term, _ := x.Dictionary().Term(i)
			postingsOf(t, x, term)
		}
	}
	return n
}

func TestViewOutlivesMergeAndDeletedFiles(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 2, MergeFactor: 3})
	if err != nil {
		t.Fatal(err)
	}
	docs := randomDocs(6, 8)
	addAll(t, w, docs[:4], 0)
	r, err := OpenReader(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := r.Acquire()
	if len(before.Segments) != 2 {
		t.Fatalf("view has %d segments, want 2", len(before.Segments))
	}

	addAll(t, w, docs[4:], 4) // the third flush triggers a merge of all three
	if err := w.WaitForMerges(); err != nil {
		t.Fatal(err)
	}
	if files := segmentFiles(t, dir); len(files) != 1 {
		t.Fatalf("segment files after the merge: %v", files)
	}
	if err := r.Refresh(); err != nil {
		t.Fatal(err)
	}
	after := r.Acquire()
	if len(after.Segments) != 1 || totalDocs(t, after) != 6 {
		t.Fatalf("refreshed view: %d segments", len(after.Segments))
	}
	// The old view's files are gone from the directory but still mapped.
	if got := totalDocs(t, before); got != 4 {
		t.Fatalf("old view holds %d documents, want 4", got)
	}
	if r.NumOpen() != 3 {
		t.Fatalf("%d segments open, want 2 old ones held by a view plus the merged one", r.NumOpen())
	}
	before.Release()
	before.Release()
	if r.NumOpen() != 1 {
		t.Fatalf("%d segments open after releasing the old view, want 1", r.NumOpen())
	}
	_ = r.Close()
	if r.NumOpen() != 1 {
		t.Fatal("closing the reader closed a segment a view still holds")
	}
	after.Release()
	if r.NumOpen() != 0 {
		t.Fatalf("%d segments still open", r.NumOpen())
	}
	if err := r.Refresh(); err == nil {
		t.Fatal("a closed reader refreshed")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestSearchWhileWritingAndMerging adds documents while another goroutine
// keeps refreshing a reader and reading every postings list it can see. Run
// with -race. The reader only ever sees whole committed states, so the
// document count never goes down, and the final index is exactly what
// indexing everything at once gives.
func TestSearchWhileWritingAndMerging(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 5, MergeFactor: 3})
	if err != nil {
		t.Fatal(err)
	}
	r, err := OpenReader(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var readErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		last := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := r.Refresh(); err != nil {
				readErr = err
				return
			}
			v := r.Acquire()
			n := 0
			for _, x := range v.Segments {
				n += x.Docs()
				if _, _, err := x.Postings("cat"); err != nil {
					readErr = err
				}
			}
			v.Release()
			if n < last {
				readErr = fmt.Errorf("document count went from %d to %d", last, n)
				return
			}
			last = n
		}
	}()

	docs := randomDocs(300, 9)
	addAll(t, w, docs, 0)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	close(stop)
	wg.Wait()
	if readErr != nil {
		t.Fatal(readErr)
	}
	segs, err := OpenSegments(dir)
	if err != nil {
		t.Fatal(err)
	}
	all, err := Merge(segs...)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(EncodeSegment(all), EncodeSegment(buildDocs(t, docs, 0))) {
		t.Fatal("index built with background merging differs from indexing everything at once")
	}
}

func TestFailedMergeIsReportedAndIndexStaysWhole(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 1, MergeFactor: 3})
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	w.mu.Lock()
	w.writeSegment = func(path string, x *Index) error {
		writes++
		if writes == 4 { // three flushes, then the merge
			return errors.New("disk full")
		}
		return WriteSegment(path, x)
	}
	w.mu.Unlock()
	addAll(t, w, randomDocs(3, 10), 0)
	if err := w.Close(); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("Close = %v, want the merge's error", err)
	}
	segs, err := OpenSegments(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 3 || len(segmentFiles(t, dir)) != 3 {
		t.Fatalf("after a failed merge: %d segments listed, files %v", len(segs), segmentFiles(t, dir))
	}
}

// A merge can retire a segment between a refresh reading the manifest and
// opening the file. The refresh must notice the newer manifest and use it.
func TestRefreshFollowsAManifestThatChangedUnderIt(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 5, MergeFactor: 1})
	if err != nil {
		t.Fatal(err)
	}
	addAll(t, w, randomDocs(10, 3), 0)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(dir)
	if err != nil || len(m.Segments) != 2 {
		t.Fatalf("manifest %+v, %v", m, err)
	}
	old := m.Segments[1].Name
	moved := "seg_999999" + segmentSuffix
	r := &Reader{dir: dir, open: map[string]*segRef{}}
	r.beforeOpen = func(string) {
		r.beforeOpen = nil // once
		b, err := os.ReadFile(filepath.Join(dir, old))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, moved), b, 0o644); err != nil {
			t.Fatal(err)
		}
		m.Segments[1].Name = moved
		js, _ := json.Marshal(m)
		if err := os.WriteFile(filepath.Join(dir, ManifestName), js, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, old)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Refresh(); err != nil {
		t.Fatalf("refresh didn't recover from the retired segment: %v", err)
	}
	defer func() { _ = r.Close() }()
	v := r.Acquire()
	defer v.Release()
	if _, ok := r.open[moved]; len(v.Segments) != 2 || !ok {
		t.Fatalf("reader holds %d segments; renamed one open: %v", len(v.Segments), ok)
	}
}

func TestRefreshReportsASegmentThatIsReallyMissing(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 5, MergeFactor: 1})
	if err != nil {
		t.Fatal(err)
	}
	addAll(t, w, randomDocs(5, 4), 0)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	m, _ := readManifest(dir)
	if err := os.Remove(filepath.Join(dir, m.Segments[0].Name)); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReader(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing segment: %v", err)
	}
}
