package index

import (
	"os"
	"reflect"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/ingest"
)

func postingsOf(t *testing.T, x *Index, term string) []Posting {
	t.Helper()
	r, ok, err := x.Postings(term)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return nil
	}
	var out []Posting
	for r.Next() {
		out = append(out, Posting{Doc: r.Doc(), Positions: append([]uint32(nil), r.Positions()...)})
	}
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	return out
}

func smallIndex(t *testing.T) *Index {
	t.Helper()
	b := NewBuilder(analysis.Analyzer{})
	docs := []struct {
		id   uint64
		text string
	}{
		{12, "The cat sat on the mat."},
		{7, "Cats chase mice; the mouse ran."},
		{40, "A dog and a cat, and another cat."},
	}
	for i, d := range docs {
		n, err := b.Add(d.id, d.text)
		if err != nil {
			t.Fatal(err)
		}
		if n != uint32(i) {
			t.Fatalf("doc %d got number %d, want %d", d.id, n, i)
		}
	}
	x, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestBuilderByHand(t *testing.T) {
	x := smallIndex(t)
	if x.Docs() != 3 {
		t.Fatalf("Docs = %d, want 3", x.Docs())
	}
	// "the", "on", "a" and "and" are stopwords but keep their positions,
	// and the rest are stemmed ("cats" to "cat", "another" to "anoth").
	// Doc 0: the(0) cat(1) sat(2) on(3) the(4) mat(5)
	// Doc 1: cats(0) chase(1) mice(2) the(3) mouse(4) ran(5)
	// Doc 2: a(0) dog(1) and(2) a(3) cat(4) and(5) another(6) cat(7)
	want := map[string][]Posting{
		"cat":   {{0, []uint32{1}}, {1, []uint32{0}}, {2, []uint32{4, 7}}},
		"mat":   {{0, []uint32{5}}},
		"mice":  {{1, []uint32{2}}},
		"mous":  {{1, []uint32{4}}},
		"dog":   {{2, []uint32{1}}},
		"chase": {{1, []uint32{1}}},
		"anoth": {{2, []uint32{6}}},
	}
	for term, w := range want {
		if got := postingsOf(t, x, term); !reflect.DeepEqual(got, w) {
			t.Errorf("postings(%q) = %v, want %v", term, got, w)
		}
	}
	if got := postingsOf(t, x, "the"); got != nil {
		t.Errorf("stopword indexed: %v", got)
	}
	info, _ := x.Dictionary().Lookup("cat")
	if info.DocFreq != 3 || info.TotalFreq != 4 {
		t.Errorf("cat: DocFreq %d TotalFreq %d, want 3 and 4", info.DocFreq, info.TotalFreq)
	}
	if ids := []uint64{x.ID(0), x.ID(1), x.ID(2)}; !reflect.DeepEqual(ids, []uint64{12, 7, 40}) {
		t.Errorf("ids = %v", ids)
	}
	if lens := []uint32{x.Length(0), x.Length(1), x.Length(2)}; !reflect.DeepEqual(lens, []uint32{3, 5, 4}) {
		t.Errorf("lengths = %v, want [3 5 4]", lens)
	}
	if avg := x.AverageLength(); avg != 4 {
		t.Errorf("AverageLength = %v", avg)
	}
}

func TestDictionaryIsSortedAndSearchable(t *testing.T) {
	x := smallIndex(t)
	d := x.Dictionary()
	prev := ""
	for i := 0; i < d.Len(); i++ {
		term, info := d.Term(i)
		if i > 0 && term <= prev {
			t.Fatalf("terms out of order: %q after %q", term, prev)
		}
		prev = term
		got, ok := d.Lookup(term)
		if !ok || got != info {
			t.Fatalf("Lookup(%q) = (%+v, %v), want %+v", term, got, ok, info)
		}
	}
	if _, ok := d.Lookup("zebra"); ok {
		t.Fatal("found a term no document has")
	}
	lo, hi := d.WithPrefix("ch")
	var got []string
	for i := lo; i < hi; i++ {
		term, _ := d.Term(i)
		got = append(got, term)
	}
	if !reflect.DeepEqual(got, []string{"chase"}) {
		t.Fatalf("WithPrefix(ch) = %v", got)
	}
	if lo, hi := d.WithPrefix("zz"); lo != hi {
		t.Fatalf("WithPrefix(zz) = [%d, %d), want empty", lo, hi)
	}
}

func TestPostingsOffsetsCoverTheBytesExactly(t *testing.T) {
	x := smallIndex(t)
	d := x.Dictionary()
	var next uint64
	for i := 0; i < d.Len(); i++ {
		_, info := d.Term(i)
		if info.Offset != next {
			t.Fatalf("term %d starts at %d, want %d", i, info.Offset, next)
		}
		next += info.Length
	}
	if next != uint64(x.PostingsSize()) {
		t.Fatalf("lists end at %d of %d bytes", next, x.PostingsSize())
	}
}

func TestBuilderRejectsRepeatedID(t *testing.T) {
	b := NewBuilder(analysis.Analyzer{})
	if _, err := b.Add(1, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Add(1, "again"); err == nil {
		t.Fatal("second document with id 1 accepted")
	}
	if b.Docs() != 1 {
		t.Fatalf("Docs = %d after a refused add", b.Docs())
	}
}

func TestBuilderRejectsPositionsGoingBack(t *testing.T) {
	b := NewBuilder(analysis.Analyzer{})
	tokens := []analysis.Token{{Term: "a", Pos: 3}, {Term: "b", Pos: 1}}
	if _, err := b.AddTokens(1, tokens); err == nil {
		t.Fatal("positions going back accepted")
	}
	if x, _ := b.Build(); x.Docs() != 0 || x.Dictionary().Len() != 0 {
		t.Fatal("a refused document left terms behind")
	}
}

func TestEmptyDocumentAndEmptyIndex(t *testing.T) {
	b := NewBuilder(analysis.Analyzer{})
	x, err := b.Build()
	if err != nil || x.Docs() != 0 || x.AverageLength() != 0 {
		t.Fatalf("empty index: %v docs %d", err, x.Docs())
	}
	if _, err := b.Add(5, "the of and"); err != nil {
		t.Fatal(err)
	}
	x, _ = b.Build()
	if x.Docs() != 1 || x.Length(0) != 0 || x.Dictionary().Len() != 0 {
		t.Fatalf("a document of stopwords: docs %d length %d terms %d", x.Docs(), x.Length(0), x.Dictionary().Len())
	}
}

func TestBuildFromCleanedArticle(t *testing.T) {
	raw, err := os.ReadFile("../ingest/testdata/article.wiki")
	if err != nil {
		t.Fatal(err)
	}
	text := ingest.Clean(string(raw))
	b := NewBuilder(analysis.Analyzer{})
	if _, err := b.Add(1, text); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Add(2, "April showers bring May flowers."); err != nil {
		t.Fatal(err)
	}
	x, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	april := postingsOf(t, x, "april")
	if len(april) != 2 || april[0].Doc != 0 || april[1].Doc != 1 {
		t.Fatalf("april postings = %v", april)
	}
	tokens := analysis.Analyzer{}.Analyze(text)
	if int(x.Length(0)) != len(tokens) {
		t.Fatalf("length %d, want %d tokens", x.Length(0), len(tokens))
	}
	// Every token of the article is in exactly one postings list.
	var total uint64
	for i := 0; i < x.Dictionary().Len(); i++ {
		_, info := x.Dictionary().Term(i)
		total += info.TotalFreq
	}
	if total != uint64(len(tokens))+5 { // "april showers bring may flowers" after stopwords
		t.Fatalf("postings hold %d occurrences, want %d", total, len(tokens)+5)
	}
}
