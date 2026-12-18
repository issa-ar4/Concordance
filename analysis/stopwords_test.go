package analysis

import (
	"reflect"
	"slices"
	"testing"
)

func TestIsStopword(t *testing.T) {
	for _, w := range []string{"the", "of", "and", "is"} {
		if !IsStopword(w) {
			t.Errorf("%q should be a stopword", w)
		}
	}
	// Words that change a query's meaning stay searchable.
	for _, w := range []string{"who", "when", "not", "where", "london", "The"} {
		if IsStopword(w) {
			t.Errorf("%q should not be a stopword", w)
		}
	}
}

func TestAnalyzeDropsStopwordsButKeepsPositions(t *testing.T) {
	got := Analyzer{}.Analyze("The Tower of London")
	if len(got) != 2 || got[0].Term != "tower" || got[1].Term != "london" {
		t.Fatalf("got %+v, want tower and london", got)
	}
	if got[0].Pos != 1 || got[1].Pos != 3 {
		t.Fatalf("positions %d and %d, want 1 and 3", got[0].Pos, got[1].Pos)
	}
}

func TestAnalyzeKeepStopwords(t *testing.T) {
	got := Analyzer{KeepStopwords: true}.Terms("The Tower of London")
	want := []string{"the", "tower", "of", "london"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestAnalyzeQueryAndDocumentAgree(t *testing.T) {
	// A query typed differently from the article still finds the same terms.
	doc := Analyzer{}.Terms("Søren Kierkegaard's work on Ångst (1844).")
	query := Analyzer{}.Terms("soren KIERKEGAARD angst")
	for _, q := range query {
		found := false
		for _, d := range doc {
			if d == q {
				found = true
			}
		}
		if !found {
			t.Errorf("query term %q not in document terms %q", q, doc)
		}
	}
}

func TestAnalyzeAllStopwords(t *testing.T) {
	if got := (Analyzer{}).Terms("of the and"); len(got) != 0 {
		t.Fatalf("got %q, want nothing", got)
	}
}

func TestAnalyzeStems(t *testing.T) {
	got := Analyzer{}.Terms("Connected connections were connecting")
	want := []string{"connect", "connect", "connect"}
	if !slices.Equal(got, want) {
		t.Fatalf("Terms = %q, want %q", got, want)
	}
}

func TestAnalyzeNoStem(t *testing.T) {
	got := Analyzer{NoStem: true}.Terms("connected connections")
	want := []string{"connected", "connections"}
	if !slices.Equal(got, want) {
		t.Fatalf("Terms = %q, want %q", got, want)
	}
}

func TestAnalyzeStemsOnlyPlainWords(t *testing.T) {
	got := Analyzer{}.Terms("the 1990s, 東京 and rivers")
	want := []string{"1990s", "東", "京", "river"}
	if !slices.Equal(got, want) {
		t.Fatalf("Terms = %q, want %q", got, want)
	}
}

// A stopword is matched as written, so "as" and "is" go before the stemmer
// could turn them into "a" and "i".
func TestAnalyzeStopwordsBeforeStemming(t *testing.T) {
	for _, w := range []string{"as", "is"} {
		if !IsStopword(w) {
			t.Skipf("%q is not on the stopword list", w)
		}
	}
	if got := (Analyzer{}).Terms("as is"); len(got) != 0 {
		t.Fatalf("Terms = %q, want none", got)
	}
}
