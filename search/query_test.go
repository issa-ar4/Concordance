package search

import (
	"slices"
	"strings"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
)

func TestParse(t *testing.T) {
	a := analysis.Analyzer{}
	cases := []struct{ in, want string }{
		{"planets", "planet"},
		{"mercury venus", "(mercuri OR venu)"},
		{"mercury OR venus", "(mercuri OR venu)"},
		{"mercury AND venus", "(mercuri AND venu)"},
		{"a OR b AND c", "(b AND c)"}, // a is a stopword; AND binds tighter
		{"mercury OR venus AND mars", "(mercuri OR (venu AND mar))"},
		{"(mercury OR venus) AND mars", "((mercuri OR venu) AND mar)"},
		{`planet -dwarf`, "(planet -dwarf)"},
		{`planet AND -dwarf`, "(planet -dwarf)"},
		{`"tower of london" bridge`, `("tower london" OR bridg)`},
		{`-"tower of london" bridge`, `(bridg -"tower london")`},
		{`-(mercury venus) planet`, "(planet -(mercuri OR venu))"},
		{"planet planet", "planet"},
		{"e-mail", `"e mail"`},
		{"mercury and venus", "(mercuri OR venu)"}, // lower case: a stopword
		{`"unclosed phrase`, `"unclos phrase"`},
		{"(open", "open"},
		{"close) planet", "(close OR planet)"},
		{"AND OR", ""},
		{"the of", ""},
		{"-dwarf", "(-dwarf)"},
	}
	for _, c := range cases {
		q := Parse(a, c.in)
		got := ""
		if q != nil {
			got = q.String()
		}
		if got != c.want {
			t.Errorf("Parse(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestBooleanSearch(t *testing.T) {
	x := build(t,
		"Mercury is the closest planet to the sun.",       // 100
		"Venus is the hottest planet.",                    // 101
		"Mercury and Venus have no moons.",                // 102
		"Pluto is a dwarf planet beyond Neptune.",         // 103
		"Mars has two moons and a thin atmosphere.",       // 104
		"Venus has a thick atmosphere of carbon dioxide.", // 105
	)
	s := NewSearcher(x)
	cases := []struct {
		q    string
		want []uint64
	}{
		{"mercury venus", []uint64{100, 101, 102, 105}},
		{"mercury AND venus", []uint64{102}},
		{"planet -dwarf", []uint64{100, 101}},
		{"planet AND -dwarf AND -venus", []uint64{100}},
		{"(mercury OR venus) AND moons", []uint64{102}},
		{"atmosphere AND venus OR pluto", []uint64{103, 105}},
		{`"thick atmosphere" OR "thin atmosphere"`, []uint64{104, 105}},
		{"moons -(mars OR mercury)", nil},
		{"-planet", nil},
		{"zebra AND planet", nil},
	}
	for _, c := range cases {
		got, err := s.Search(c.q, 10)
		if err != nil {
			t.Fatal(err)
		}
		if g := sorted(ids(got)); !slices.Equal(g, c.want) {
			t.Errorf("%s found %v, want %v", c.q, g, c.want)
		}
	}
	// AND adds the clauses' scores; it never scores below one of them alone.
	both, _ := s.Search("mercury AND venus", 1)
	one, _ := s.Search("mercury", 10)
	for _, r := range one {
		if r.ID == 102 && both[0].Score <= r.Score {
			t.Fatalf("AND score %v not above one term's %v", both[0].Score, r.Score)
		}
	}
}

func TestSnippetPicksTheDensestWindowAndHighlights(t *testing.T) {
	a := analysis.Analyzer{}
	text := strings.Repeat("Filler words about nothing much at all. ", 10) +
		"The Tower of London stands on the Thames, and the tower is old. " +
		strings.Repeat("More filler follows here for a while. ", 10)
	terms := HighlightTerms(Parse(a, `"tower of london" thames`))
	s := MakeSnippet(a, text, terms, 16)
	got := s.Mark("[", "]")
	for _, want := range []string{"[Tower] of [London]", "[Thames]", "[tower]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("snippet %q lacks %q", got, want)
		}
	}
	if !s.ClippedStart || !s.ClippedEnd || !strings.HasPrefix(got, "… ") || !strings.HasSuffix(got, " …") {
		t.Fatalf("snippet %q should be clipped at both ends", got)
	}
	if n := len(strings.Fields(s.Text)); n > 16 {
		t.Fatalf("snippet has %d words, asked for 16", n)
	}
	for _, h := range s.Highlights {
		if w := s.Text[h[0]:h[1]]; strings.ToLower(w) != "tower" && strings.ToLower(w) != "london" && w != "Thames" {
			t.Fatalf("highlighted %q", w)
		}
	}
}

func TestSnippetEdgeCases(t *testing.T) {
	a := analysis.Analyzer{}
	// No match: the opening of the text.
	s := MakeSnippet(a, "One two three four five six.", map[string]bool{"zebra": true}, 3)
	if s.Mark("[", "]") != "One two three …" {
		t.Fatalf("no-match snippet %q", s.Mark("[", "]"))
	}
	// Stemming: the query said planet, the text says planets.
	s = MakeSnippet(a, "Eight planets\n\norbit the Sun.", HighlightTerms(Parse(a, "planet")), 10)
	if got := s.Mark("<b>", "</b>"); got != "Eight <b>planets</b> orbit the Sun." {
		t.Fatalf("got %q", got)
	}
	// Excluded words aren't highlighted; stopwords never are.
	s = MakeSnippet(a, "The dwarf planet", HighlightTerms(Parse(a, "planet -dwarf the")), 10)
	if got := s.Mark("[", "]"); got != "The dwarf [planet]" {
		t.Fatalf("got %q", got)
	}
	if s := MakeSnippet(a, "", map[string]bool{"x": true}, 10); s.Text != "" {
		t.Fatalf("empty text gave %q", s.Text)
	}
}
