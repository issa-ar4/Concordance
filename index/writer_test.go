package index

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
)

var words = strings.Fields("cat dog mouse planet star moon river ocean stone tree city music light paper glass")

// randomDocs makes n short documents from a small vocabulary, so terms repeat
// across documents and segments.
func randomDocs(n int, seed uint64) []string {
	rng := rand.New(rand.NewPCG(seed, 0))
	docs := make([]string, n)
	for i := range docs {
		var b strings.Builder
		for range 3 + rng.IntN(12) {
			b.WriteString(words[rng.IntN(len(words))])
			b.WriteByte(' ')
		}
		docs[i] = b.String()
	}
	return docs
}

func buildDocs(t *testing.T, docs []string, first int) *Index {
	t.Helper()
	b := NewBuilder(analysis.Analyzer{})
	for i, text := range docs {
		n := first + i
		if _, err := b.AddDocument(uint64(1000+n), fmt.Sprintf("Doc %d", n), fmt.Sprintf("u/%d", n), text); err != nil {
			t.Fatal(err)
		}
	}
	x, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestMergeMatchesBuildingAtOnce(t *testing.T) {
	docs := randomDocs(60, 1)
	whole := buildDocs(t, docs, 0)
	parts := []*Index{buildDocs(t, docs[:7], 0), buildDocs(t, docs[7:31], 7), buildDocs(t, docs[31:], 31)}
	merged, err := Merge(parts...)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(EncodeSegment(merged), EncodeSegment(whole)) {
		t.Fatal("merging three segments gave a different segment than indexing everything at once")
	}
}

func TestMergeEdgeCases(t *testing.T) {
	empty, err := Merge()
	if err != nil || empty.Docs() != 0 || empty.Dictionary().Len() != 0 {
		t.Fatalf("Merge() = %d docs, %v", empty.Docs(), err)
	}
	x := smallIndex(t)
	alone, err := Merge(x)
	if err != nil || !bytes.Equal(EncodeSegment(alone), EncodeSegment(x)) {
		t.Fatalf("merging one segment changed it: %v", err)
	}
	withEmpty, err := Merge(empty, x, empty)
	if err != nil || !bytes.Equal(EncodeSegment(withEmpty), EncodeSegment(x)) {
		t.Fatalf("empty segments changed the merge: %v", err)
	}
}

func TestTieredPolicy(t *testing.T) {
	p := TieredPolicy{FlushDocs: 10, Factor: 3}
	for docs, want := range map[int]int{1: 0, 10: 0, 11: 1, 30: 1, 31: 2, 90: 2, 91: 3} {
		if got := p.Tier(docs); got != want {
			t.Errorf("Tier(%d) = %d, want %d", docs, got, want)
		}
	}
	cases := []struct {
		sizes      []int
		start, end int
		ok         bool
	}{
		{nil, 0, 0, false},
		{[]int{10, 10}, 0, 0, false},
		{[]int{10, 10, 10}, 0, 3, true},
		{[]int{30, 30, 10, 10, 10, 10}, 2, 5, true}, // the oldest three of the run
		{[]int{30, 10, 30, 10, 30}, 0, 0, false},    // same tier but not neighbours
		{[]int{90, 30, 30, 30}, 1, 4, true},
		{[]int{5, 7, 10}, 0, 3, true}, // a short last flush is still tier 0
	}
	for _, c := range cases {
		start, end, ok := p.Find(c.sizes)
		if start != c.start || end != c.end || ok != c.ok {
			t.Errorf("Find(%v) = %d, %d, %v; want %d, %d, %v", c.sizes, start, end, ok, c.start, c.end, c.ok)
		}
	}
	if _, _, ok := (TieredPolicy{FlushDocs: 10, Factor: 1}).Find([]int{1, 1, 1}); ok {
		t.Error("a factor below 2 must turn merging off")
	}
}

func addAll(t *testing.T, w *Writer, docs []string, first int) {
	t.Helper()
	for i, text := range docs {
		n := first + i
		if err := w.Add(uint64(1000+n), fmt.Sprintf("Doc %d", n), fmt.Sprintf("u/%d", n), text); err != nil {
			t.Fatal(err)
		}
	}
}

// segmentFiles lists the segment files in dir.
func segmentFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*"+segmentSuffix))
	if err != nil {
		t.Fatal(err)
	}
	for i := range files {
		files[i] = filepath.Base(files[i])
	}
	return files
}

func TestWriterFlushesFullBuffers(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 3, MergeFactor: 1})
	if err != nil {
		t.Fatal(err)
	}
	addAll(t, w, randomDocs(7, 2), 0)
	if got := w.SegmentDocs(); !slices.Equal(got, []int{3, 3}) {
		t.Fatalf("after 7 documents: segments %v, want [3 3] and 1 buffered", got)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := w.SegmentDocs(); !slices.Equal(got, []int{3, 3, 1}) {
		t.Fatalf("after Close: segments %v, want [3 3 1]", got)
	}
	if err := w.Add(9999, "", "", "late"); err == nil {
		t.Fatal("a closed writer accepted a document")
	}
}

func TestWriterMergesTiers(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 2, MergeFactor: 3})
	if err != nil {
		t.Fatal(err)
	}
	docs := randomDocs(22, 3)
	addAll(t, w, docs[:18], 0)
	if err := w.WaitForMerges(); err != nil {
		t.Fatal(err)
	}
	// Nine flushes of 2: every three merge into 6, and three 6s into 18.
	if got := w.SegmentDocs(); !slices.Equal(got, []int{18}) {
		t.Fatalf("after 18 documents: segments %v, want [18]", got)
	}
	addAll(t, w, docs[18:], 18)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := w.SegmentDocs(); !slices.Equal(got, []int{18, 2, 2}) {
		t.Fatalf("after 22 documents: segments %v, want [18 2 2]", got)
	}
	// Merged-away files are gone; only the live segments remain.
	if files := segmentFiles(t, dir); len(files) != 3 {
		t.Fatalf("segment files on disk: %v, want 3", files)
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
		t.Fatal("the merged index differs from indexing every document at once")
	}
}

func TestWriterReopens(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 4})
	if err != nil {
		t.Fatal(err)
	}
	docs := randomDocs(10, 4)
	addAll(t, w, docs[:6], 0)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	w, err = OpenWriter(dir, WriterOptions{FlushDocs: 4})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add(1003, "", "", "again"); err == nil {
		t.Fatal("reopened writer accepted an id already in the index")
	}
	addAll(t, w, docs[6:], 6)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	segs, err := OpenSegments(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ids []uint64
	for _, x := range segs {
		ids = append(ids, x.ids...)
	}
	if len(ids) != 10 || ids[0] != 1000 || ids[9] != 1009 {
		t.Fatalf("ids after reopening: %v", ids)
	}
}

func TestWriterCleansUpLeftovers(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 2})
	if err != nil {
		t.Fatal(err)
	}
	addAll(t, w, randomDocs(4, 5), 0)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// What a crash during a merge or a manifest write would leave.
	for _, name := range []string{"seg_000099.cseg", ".segments.json.tmp-123", ".seg_000100.cseg.tmp-9"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("junk"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w, err = OpenWriter(dir, WriterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{"seg_000001.cseg", "seg_000002.cseg", ManifestName}; !reflect.DeepEqual(names, want) {
		t.Fatalf("files after reopening: %v, want %v", names, want)
	}
}

func TestOpenSegmentsChecksManifest(t *testing.T) {
	dir := t.TempDir()
	if _, err := OpenSegments(dir); !os.IsNotExist(err) {
		t.Fatalf("no manifest: err = %v, want not-exist", err)
	}
	w, err := OpenWriter(dir, WriterOptions{FlushDocs: 2})
	if err != nil {
		t.Fatal(err)
	}
	addAll(t, w, randomDocs(2, 6), 0)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"version":  `{"version": 2, "segments": []}`,
		"escape":   `{"version": 1, "segments": [{"name": "../seg_000001.cseg", "docs": 2}]}`,
		"count":    `{"version": 1, "segments": [{"name": "seg_000001.cseg", "docs": 3}]}`,
		"missing":  `{"version": 1, "segments": [{"name": "seg_000042.cseg", "docs": 2}]}`,
		"not json": `{`,
	} {
		if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenSegments(dir); err == nil {
			t.Errorf("%s: a bad manifest was accepted", name)
		}
	}
}
