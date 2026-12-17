package analysis

import (
	"reflect"
	"strings"
	"testing"
)

func terms(tokens []Token) []string {
	out := make([]string, len(tokens))
	for i, t := range tokens {
		out[i] = t.Term
	}
	return out
}

func TestTokenizeTerms(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
	}{
		{"spaces and punctuation", "Hello, world! It's   fine.", []string{"hello", "world", "it", "fine"}}, // "it's" looks like a possessive
		{"empty", "", nil},
		{"only punctuation", "--- ... !!", nil},
		{"hyphens split", "state-of-the-art", []string{"state", "of", "the", "art"}},
		{"contraction joins", "don't", []string{"dont"}},
		{"curly apostrophe", "don\u2019t", []string{"dont"}},
		{"possessive dropped", "Einstein's theory", []string{"einstein", "theory"}},
		{"curly possessive dropped", "Einstein\u2019s", []string{"einstein"}},
		{"plural possessive", "the players' union", []string{"the", "players", "union"}},
		{"leading quote", "'quoted'", []string{"quoted"}},
		{"decimal kept", "pi is 3.14", []string{"pi", "is", "3.14"}},
		{"thousands joined", "1,000 people", []string{"1000", "people"}},
		{"sentence-ending number", "It was 1969.", []string{"it", "was", "1969"}},
		{"acronym", "the U.S.A. and the U.K.", []string{"the", "usa", "and", "the", "uk"}},
		{"lowercase acronym", "e.g. this", []string{"eg", "this"}},
		{"initial is not an acronym", "J. Smith", []string{"j", "smith"}},
		{"title is not an acronym", "Mr. Smith", []string{"mr", "smith"}},
		{"letters and digits mix", "COVID-19 and mp3", []string{"covid", "19", "and", "mp3"}},
		{"accents folded", "Café Müller naïve", []string{"cafe", "muller", "naive"}},
		{"letters without marks", "Søren Łódź Straße Æsir", []string{"soren", "lodz", "strasse", "aesir"}},
		{"ligature and full width", "ﬁnd ＡＢＣ１２３", []string{"find", "abc123"}},
		{"greek and cyrillic", "Αθήνα Москва", []string{"αθηνα", "москва"}},
		{"cjk one rune each", "東京tower", []string{"東", "京", "tower"}},
		{"combining marks kept in word", "cafe\u0301 ok", []string{"cafe", "ok"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := terms(Tokenize(c.in))
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("Tokenize(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestTokenizeOffsetsPointIntoOriginal(t *testing.T) {
	text := "Ångström's café, 3.14 — U.S. 東京"
	for _, tok := range Tokenize(text) {
		raw := text[tok.Start:tok.End]
		if got := Normalize(trimPossessive(raw)); got != tok.Term {
			t.Errorf("token %q: text at [%d:%d] is %q, which normalizes to %q",
				tok.Term, tok.Start, tok.End, raw, got)
		}
	}
	toks := Tokenize(text)
	if first := toks[0]; text[first.Start:first.End] != "Ångström's" {
		t.Errorf("first token covers %q, want the whole word with its possessive", text[first.Start:first.End])
	}
}

func TestTokenizePositionsCount(t *testing.T) {
	toks := Tokenize("one two, three")
	for i, tok := range toks {
		if tok.Pos != i {
			t.Fatalf("token %d (%q) has position %d", i, tok.Term, tok.Pos)
		}
	}
}

func TestTokenizeDropsOverlongTokens(t *testing.T) {
	long := strings.Repeat("x", MaxTokenLen+1)
	exact := strings.Repeat("y", MaxTokenLen)
	got := terms(Tokenize("a " + long + " " + exact + " b"))
	want := []string{"a", exact, "b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A dropped token takes no position.
	toks := Tokenize("a " + long + " b")
	if toks[1].Pos != 1 {
		t.Fatalf("token after an overlong one has position %d, want 1", toks[1].Pos)
	}
}

func TestTokenizeInvalidUTF8(t *testing.T) {
	got := terms(Tokenize("ok \xff\xfe fine"))
	want := []string{"ok", "fine"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestNormalize(t *testing.T) {
	cases := map[string]string{
		"HELLO":    "hello",
		"Ünïcödé":  "unicode",
		"Ⅻ":        "xii", // roman numeral, NFKC maps it to letters
		"3.14":     "3.14",
		"1,000":    "1000",
		"U.S.":     "us",
		"İstanbul": "istanbul",
		"":         "",
	}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}
