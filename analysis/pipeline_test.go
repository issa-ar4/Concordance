package analysis_test

import (
	"os"
	"slices"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/ingest"
)

// TestCleanedArticle runs a real wikitext fixture through the cleaner and the
// analyzer, the way indexing will.
func TestCleanedArticle(t *testing.T) {
	raw, err := os.ReadFile("../ingest/testdata/article.wiki")
	if err != nil {
		t.Fatal(err)
	}
	text := ingest.Clean(string(raw))
	tokens := analysis.Analyzer{}.Analyze(text)
	if len(tokens) == 0 {
		t.Fatal("no tokens from the cleaned article")
	}

	last := -1
	for _, tok := range tokens {
		if tok.Pos <= last {
			t.Fatalf("positions not increasing at %q: %d after %d", tok.Term, tok.Pos, last)
		}
		last = tok.Pos
		if analysis.IsStopword(tok.Term) {
			t.Fatalf("stopword %q left in the output", tok.Term)
		}
		if analysis.Normalize(tok.Term) != tok.Term {
			t.Fatalf("term %q is not in normalized form", tok.Term)
		}
		if tok.Start < 0 || tok.End > len(text) || tok.Start >= tok.End {
			t.Fatalf("term %q has bad offsets [%d:%d]", tok.Term, tok.Start, tok.End)
		}
	}

	terms := analysis.Analyzer{}.Terms(text)
	for _, want := range wantTerms {
		if !slices.Contains(terms, want) {
			t.Errorf("expected term %q in the article", want)
		}
	}
}

var wantTerms = []string{"april", "fourth", "month", "gregorian", "calendar", "30", "latin", "aperire", "easter"}
