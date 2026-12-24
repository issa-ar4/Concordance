package search

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/index"
)

func TestPhraseFreqByHand(t *testing.T) {
	cases := []struct {
		positions [][]uint32
		offsets   []int
		want      int
	}{
		{[][]uint32{{1, 5, 9}, {2, 6, 20}, {3, 30}}, []int{0, 1, 2}, 1},
		{[][]uint32{{1, 5, 9}, {2, 6, 10}, {3, 7, 11}}, []int{0, 1, 2}, 3},
		{[][]uint32{{1, 4}, {3, 6}}, []int{0, 2}, 2}, // a stopword gap of one
		{[][]uint32{{1, 4}, {2, 5}}, []int{0, 2}, 0}, // adjacent, but the phrase has a gap
		{[][]uint32{{7}, {1, 2, 3}}, []int{0, 1}, 0},
		{[][]uint32{{3, 4}, {3, 4}}, []int{0, 1}, 1}, // "new new": the same term twice
	}
	for _, c := range cases {
		if got := phraseFreq(c.positions, c.offsets); got != c.want {
			t.Errorf("phraseFreq(%v, %v) = %d, want %d", c.positions, c.offsets, got, c.want)
		}
	}
}

func TestParsePhraseKeepsStopwordGaps(t *testing.T) {
	p := ParsePhrase(analysis.Analyzer{}, "The Tower of London")
	if !slices.Equal(p.Terms, []string{"tower", "london"}) || !slices.Equal(p.Offsets, []int{0, 2}) {
		t.Fatalf("got %v %v", p.Terms, p.Offsets)
	}
}

func TestSplitQuery(t *testing.T) {
	loose, phrases := splitQuery(`bridge "tower of london" old "new york`)
	if strings.Fields(loose)[0] != "bridge" || strings.Fields(loose)[1] != "old" || len(strings.Fields(loose)) != 2 {
		t.Fatalf("loose = %q", loose)
	}
	if !slices.Equal(phrases, []string{"tower of london", "new york"}) {
		t.Fatalf("phrases = %q", phrases)
	}
}

func ids(results []Result) []uint64 {
	out := make([]uint64, len(results))
	for i, r := range results {
		out[i] = r.ID
	}
	return out
}

func TestPhraseSearch(t *testing.T) {
	x := build(t,
		"The Tower of London is old.",                     // 100: the phrase
		"London has a tall tower.",                        // 101: both words, wrong order
		"Tower London bridge.",                            // 102: adjacent, no gap
		"Tower of London, and the tower in london again.", // 103: twice
		"A bridge.", // 104
	)
	s := NewSearcher(x)
	got, err := s.Search(`"tower of london"`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(got), []uint64{103, 100}) {
		t.Fatalf(`"tower of london" found %v, want 103 (twice) then 100`, ids(got))
	}
	got, _ = s.Search(`"tower of london" bridge`, 10)
	if want := []uint64{100, 102, 103, 104}; !slices.Equal(sorted(ids(got)), want) {
		t.Fatalf("phrase or bridge found %v, want %v", ids(got), want)
	}
	// A one-word phrase is the word; a phrase of only stopwords is nothing.
	a, _ := s.Search(`"bridge"`, 10)
	b, _ := s.Search(`bridge`, 10)
	if !slices.Equal(ids(a), ids(b)) || a[0].Score != b[0].Score {
		t.Fatal("a one-word phrase scored differently from the word")
	}
	if got, _ := s.Search(`"of the"`, 10); len(got) != 0 {
		t.Fatalf("a phrase of stopwords matched %v", ids(got))
	}
	if got, _ := s.Search(`"tower zebra"`, 10); len(got) != 0 {
		t.Fatalf("a phrase with a missing word matched %v", ids(got))
	}
}

func sorted(xs []uint64) []uint64 {
	out := slices.Clone(xs)
	slices.Sort(out)
	return out
}

// TestPhraseMatchesBruteForce compares matchPhrase with scanning every
// document's tokens, on random documents over a small vocabulary with
// stopwords mixed in, so phrases with and without gaps occur often.
func TestPhraseMatchesBruteForce(t *testing.T) {
	vocab := []string{"red", "fox", "dog", "the", "of", "runs", "a", "blue"}
	rng := rand.New(rand.NewPCG(3, 3))
	var docs []string
	for range 200 {
		var words []string
		for range 3 + rng.IntN(25) {
			words = append(words, vocab[rng.IntN(len(vocab))])
		}
		docs = append(docs, strings.Join(words, " "))
	}
	x := build(t, docs...)
	a := analysis.Analyzer{}
	for q := 0; q < 60; q++ {
		var words []string
		for range 2 + rng.IntN(3) {
			words = append(words, vocab[rng.IntN(len(vocab))])
		}
		p := ParsePhrase(a, strings.Join(words, " "))
		if len(p.Terms) < 2 {
			continue
		}
		got, err := matchPhrase(x, p)
		if err != nil {
			t.Fatal(err)
		}
		var want []phraseMatch
		for d, text := range docs {
			at := map[int]string{}
			for _, tok := range a.Analyze(text) {
				at[tok.Pos] = tok.Term
			}
			n := 0
			for pos := range at {
				ok := true
				for i, term := range p.Terms {
					if at[pos+p.Offsets[i]] != term {
						ok = false
						break
					}
				}
				if ok {
					n++
				}
			}
			if n > 0 {
				want = append(want, phraseMatch{doc: uint32(d), freq: n})
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("phrase %s: got %v, want %v", p, got, want)
		}
	}
}

func TestPhraseScoresAcrossSegments(t *testing.T) {
	docs := []string{
		"new york is a city", "york new", "new york new york", "the new art of york",
		"new jersey and new york", "old york", "new", "a new york minute",
	}
	whole := build(t, docs...)
	w, err := index.OpenWriter(t.TempDir(), index.WriterOptions{FlushDocs: 3, MergeFactor: 10})
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range docs {
		if err := w.Add(uint64(100+i), "", "", text); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	parts, err := index.OpenSegments(w.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 3 {
		t.Fatalf("want 3 segments, got %d", len(parts))
	}
	for _, q := range []string{`"new york"`, `"new york" minute`, `"york new"`} {
		want, _ := NewSearcher(whole).Search(q, 10)
		got, _ := NewSearcher(parts...).Search(q, 10)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: three segments gave %v, one gave %v", q, got, want)
		}
	}
}
