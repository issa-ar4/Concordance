package eval

import (
	"bytes"
	"compress/gzip"
	"os"
	"strings"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/hybrid"
	"github.com/issa-ar4/concordance/index"
	"github.com/issa-ar4/concordance/search"
	"github.com/issa-ar4/concordance/vector"
)

const nqLines = `{"question_text": "who sings love will keep us alive", "document_url": "https://en.wikipedia.org//w/index.php?title=Love_Will_Keep_Us_Alive&amp;oldid=850000", "example_id": 1}
{"question_text": "what is the capital of peru", "document_title": "Lima"}
{"question_text": "  ", "document_title": "Skipped"}
{"question_text": "no title here", "document_url": "https://example.com/"}

{"question_text": "a /wiki/ url", "document_url": "https://en.wikipedia.org/wiki/Machu_Picchu"}
`

func TestLoadNQPlainAndGzipped(t *testing.T) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	_, _ = w.Write([]byte(nqLines))
	_ = w.Close()
	for name, data := range map[string][]byte{"plain": []byte(nqLines), "gzip": gz.Bytes()} {
		qs, err := LoadNQ(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := []Question{
			{"who sings love will keep us alive", "Love_Will_Keep_Us_Alive"},
			{"what is the capital of peru", "Lima"},
			{"a /wiki/ url", "Machu_Picchu"},
		}
		if len(qs) != len(want) {
			t.Fatalf("%s: %d questions %v, want %d", name, len(qs), qs, len(want))
		}
		for i := range want {
			if qs[i] != want[i] {
				t.Fatalf("%s: question %d = %+v, want %+v", name, i, qs[i], want[i])
			}
		}
	}
	if _, err := LoadNQ(strings.NewReader("{not json\n")); err == nil {
		t.Fatal("bad JSON was accepted")
	}
}

func TestLoadTSV(t *testing.T) {
	qs, err := LoadTSV(strings.NewReader("# comment\n\nwho\tSomeone\n what \t Thing \n"))
	if err != nil || len(qs) != 2 || qs[1] != (Question{"what", "Thing"}) {
		t.Fatalf("%v %v", qs, err)
	}
	if _, err := LoadTSV(strings.NewReader("no tab here\n")); err == nil {
		t.Fatal("a line without a tab was accepted")
	}
}

func TestTheHandWrittenSetParses(t *testing.T) {
	f, err := os.Open("testdata/simplewiki.tsv")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	qs, err := LoadTSV(f)
	if err != nil || len(qs) < 20 {
		t.Fatalf("%d questions, %v", len(qs), err)
	}
}

func TestNormalizeTitle(t *testing.T) {
	cases := map[string]string{
		"love_will_keep_us_alive": "Love will keep us alive",
		"  Mercury   (planet) ":   "Mercury (planet)",
		"éclair":                  "Éclair",
		"e\u0301clair":            "Éclair", // decomposed accent, NFC'd
		"iPod":                    "IPod",
		"":                        "",
	}
	for in, want := range cases {
		if got := NormalizeTitle(in); got != want {
			t.Errorf("NormalizeTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// fixture indexes four articles, with vectors that know "felines" are
// about cats though the word never appears.
func fixture(t *testing.T) *hybrid.Engine {
	t.Helper()
	b := index.NewBuilder(analysis.Analyzer{})
	h, _ := vector.NewHNSW(4, vector.HNSWConfig{M: 4, EfConstruction: 16, Seed: 1})
	for _, d := range []struct {
		id          uint64
		title, text string
		vec         []float32
	}{
		{1, "Cat", "the cat is a small pet", []float32{0, 1, 0, 0}},
		{2, "Lion", "a big wild feline that lives in africa", []float32{0.3, 0.9, 0, 0}},
		{3, "Dog", "a dog is a pet that barks", []float32{0, 0, 1, 0}},
		{4, "Car", "a car has four wheels and an engine", []float32{0, 0, 0, 1}},
	} {
		if _, err := b.AddDocument(d.id, d.title, "", d.text); err != nil {
			t.Fatal(err)
		}
		if err := h.Insert(int64(d.id), d.vec); err != nil {
			t.Fatal(err)
		}
	}
	x, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	return hybrid.New(search.NewSearcher(x), h)
}

func TestEvaluateByHand(t *testing.T) {
	e := fixture(t)
	qs := []Question{
		{"small pet", "Cat"},             // BM25: Cat first, Dog second
		{"king of the jungle", "lion"},   // no keyword matches; the vector finds it
		{"barks", "Dog"},                 // BM25 first
		{"what is a unicorn", "Unicorn"}, // not in the index
	}
	judged, missing := Match(qs, Titles(e.Keywords))
	if missing != 1 || len(judged) != 3 || judged[1].Target != 2 {
		t.Fatalf("matched %+v, %d missing", judged, missing)
	}
	judged[0].Vector = []float32{0, 1, 0.1, 0}
	judged[1].Vector = []float32{0.3, 0.9, 0, 0}
	judged[2].Vector = []float32{0, 0, 1, 0}
	scores, err := Evaluate(e, judged, []hybrid.Mode{hybrid.ModeBM25, hybrid.ModeVector, hybrid.ModeHybrid})
	if err != nil {
		t.Fatal(err)
	}
	bm, vec := scores[0], scores[1]
	// BM25 finds Cat and Dog at rank 1 and misses Lion: recall 2/3, MRR 2/3.
	if bm.Found != 2 || bm.RecallAtK != 2.0/3 || bm.MRRAtK != 2.0/3 || len(bm.Misses) != 1 || bm.Misses[0].Title != "lion" {
		t.Fatalf("bm25: %+v", bm)
	}
	// The vector list ranks each target first.
	if vec.Found != 3 || vec.MRRAtK != 1 {
		t.Fatalf("vector: %+v", vec)
	}
	if !strings.Contains(Table(scores), "| vector | 3 | 1.0000 | 1.0000 |") {
		t.Fatalf("table:\n%s", Table(scores))
	}
	judged[0].Vector = nil
	if _, err := Evaluate(e, judged, []hybrid.Mode{hybrid.ModeHybrid}); err != ErrNoVectors {
		t.Fatalf("hybrid without vectors: %v", err)
	}
	if _, err := Evaluate(e, judged, []hybrid.Mode{hybrid.ModeBM25}); err != nil {
		t.Fatalf("bm25 needs no vectors: %v", err)
	}
}
