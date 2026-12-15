package ingest

import (
	"os"
	"strings"
	"testing"
)

func TestCleanCases(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"bold and italic", "'''April''' is ''the'' '''''fourth''''' month.", "April is the fourth month."},
		{"plain link", "the [[month]] of", "the month of"},
		{"piped link", "in [[Northern Hemisphere|the north]]", "in the north"},
		{"link trail", "two [[bus]]es", "two buses"},
		{"leading colon link", "see [[:Category:Months]]", "see Category:Months"},
		{"category dropped", "Text.[[Category:Months]]", "Text."},
		{"interlanguage dropped", "Text.[[fr:Avril]][[simple:April]]", "Text."},
		{"file with nested link", "[[File:A.jpg|thumb|A [[flower]] in April]]Spring.", "Spring."},
		{"template", "Born{{circa|1900}} in Paris.", "Born in Paris."},
		{"nested template", "A{{outer|{{inner|x}}|y}}B", "AB"},
		{"infobox over lines", "{{Infobox person\n| name = X\n| born = {{birth date|1900|1|1}}\n}}\nX was a poet.", "X was a poet."},
		{"ref with content", "Fact.<ref name=\"a\">{{cite web|url=http://x}}</ref> Next.", "Fact. Next."},
		{"self-closing ref", "Fact.<ref name=\"a\" /> Next.", "Fact. Next."},
		{"comment", "Visible<!-- hidden\nnote --> text", "Visible text"},
		{"math", "Area is <math>\\pi r^2</math> units.", "Area is units."},
		{"external link with label", "See [https://example.org the site] now.", "See the site now."},
		{"bare external link", "See [https://example.org] now.", "See now."},
		{"other tags keep text", "H<sub>2</sub>O and <small>tiny</small>", "H2O and tiny"},
		{"br becomes space", "one<br/>two", "one two"},
		{"entities", "Tom &amp; Jerry&nbsp;show", "Tom & Jerry\u00a0show"},
		{"magic word", "__NOTOC__Text", "Text"},
		{"heading", "Intro.\n\n== History ==\nOld.", "Intro.\n\nHistory\nOld."},
		{"list markers", "* one\n** two\n# three\n: indented", "one\ntwo\nthree\nindented"},
		{"horizontal rule", "a\n----\nb", "a\n\nb"},
		{"blank lines collapse", "a\n\n\n\nb\n\n", "a\n\nb"},
		{"unclosed link", "broken [[link", "broken link"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Clean(c.in); got != c.want {
				t.Errorf("Clean(%q)\n got %q\nwant %q", c.in, got, c.want)
			}
		})
	}
}

func TestCleanRemovesTables(t *testing.T) {
	in := "Before.\n{| class=\"wikitable\"\n|-\n! Month !! Days\n|-\n| April || 30\n{|\n| nested\n|}\n|}\nAfter."
	if got, want := Clean(in), "Before.\nAfter."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCleanSkipsEndSections(t *testing.T) {
	in := strings.Join([]string{
		"Lead.",
		"== Events ==",
		"Things happened.",
		"== See also ==",
		"* [[May]]",
		"== References ==",
		"{{reflist}}",
		"=== Sources ===",
		"* A book",
		"== Legacy ==",
		"Still here.",
		"== Other websites ==",
		"* [https://example.org Site]",
	}, "\n")
	want := "Lead.\nEvents\nThings happened.\nLegacy\nStill here."
	if got := Clean(in); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestCleanKeepsSubsectionsOfKeptSections(t *testing.T) {
	in := "== History ==\nA.\n=== Notes on dates ===\nB."
	if got, want := Clean(in), "History\nA.\nNotes on dates\nB."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCleanRealisticArticle(t *testing.T) {
	data, err := os.ReadFile("testdata/article.wiki")
	if err != nil {
		t.Fatal(err)
	}
	got := Clean(string(data))
	for _, bad := range []string{"{{", "}}", "[[", "]]", "<ref", "'''", "{|", "Category:", "cite"} {
		if strings.Contains(got, bad) {
			t.Errorf("cleaned text still contains %q:\n%s", bad, got)
		}
	}
	for _, want := range []string{
		"April is the fourth month of the year in the Gregorian calendar",
		"It has 30 days.",
		"The name may come from the Latin word aperire",
		"Easter",
		"In the Northern Hemisphere, April is in spring.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("cleaned text is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Other websites") || strings.Contains(got, "timeanddate") {
		t.Errorf("end section was not skipped:\n%s", got)
	}
}

func TestCleanIsIdempotentOnPlainText(t *testing.T) {
	plain := "April is the fourth month.\n\nIt has 30 days."
	if got := Clean(plain); got != plain {
		t.Fatalf("plain text changed: %q", got)
	}
}
