package search

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/issa-ar4/concordance/analysis"
)

// Snippet is a short passage of an article around the query's terms.
// Highlights are byte ranges of Text, in order and not overlapping, so a
// caller can mark them however it renders: bold in HTML, brackets in a
// terminal.
type Snippet struct {
	Text       string
	Highlights [][2]int
	// Clipped reports whether text was cut from the front or the back.
	ClippedStart, ClippedEnd bool
}

// DefaultSnippetWords is about two lines of text.
const DefaultSnippetWords = 30

// MakeSnippet picks the window of about words tokens that holds the most
// distinct query terms, breaking ties by the most matches and then the
// earliest window, and highlights every query term in it. Terms are
// compared after analysis, so "planets" highlights for a query on "planet".
// With no term in the text it returns the opening of the article.
func MakeSnippet(a analysis.Analyzer, text string, terms map[string]bool, words int) Snippet {
	if words <= 0 {
		words = DefaultSnippetWords
	}
	// Stopwords count towards the window's size but are never highlighted,
	// so tokenize everything and analyze each token on its own.
	tokens := analysis.Tokenize(text)
	hit := make([]string, len(tokens))
	for i, t := range tokens {
		if got := a.Terms(text[t.Start:t.End]); len(got) == 1 && terms[got[0]] {
			hit[i] = got[0]
		}
	}
	if len(tokens) == 0 {
		return Snippet{}
	}
	best, bestDistinct, bestCount := 0, -1, -1
	counts := map[string]int{}
	distinct, count := 0, 0
	for end := 0; end < len(tokens); end++ {
		if h := hit[end]; h != "" {
			if counts[h] == 0 {
				distinct++
			}
			counts[h]++
			count++
		}
		start := end - words + 1
		if start > 0 {
			if h := hit[start-1]; h != "" {
				counts[h]--
				if counts[h] == 0 {
					distinct--
				}
				count--
			}
		}
		if start < 0 && end != len(tokens)-1 {
			continue // the first full window, or the whole text if shorter
		}
		if distinct > bestDistinct || (distinct == bestDistinct && count > bestCount) {
			best, bestDistinct, bestCount = max(start, 0), distinct, count
		}
	}
	// Move the window so the first match isn't hard against its start,
	// which reads better: about a quarter of the window comes before it.
	for i := best; i < min(best+words, len(tokens)); i++ {
		if hit[i] != "" {
			best = max(0, min(i-words/4, len(tokens)-words))
			break
		}
	}
	last := min(best+words, len(tokens)) - 1
	from, to := tokens[best].Start, tokens[last].End
	// Keep closing punctuation that belongs to the last word.
	for to < len(text) {
		r, n := utf8.DecodeRuneInString(text[to:])
		if !unicode.IsPunct(r) || r == '(' || r == '[' {
			break
		}
		to += n
	}
	s := Snippet{ClippedStart: best > 0, ClippedEnd: last < len(tokens)-1}
	var b strings.Builder
	at := from
	for i := best; i <= last; i++ {
		t := tokens[i]
		b.WriteString(collapse(text[at:t.Start]))
		if hit[i] != "" {
			s.Highlights = append(s.Highlights, [2]int{b.Len(), b.Len() + t.End - t.Start})
		}
		b.WriteString(text[t.Start:t.End])
		at = t.End
	}
	b.WriteString(collapse(text[at:to]))
	s.Text = b.String()
	return s
}

// collapse turns each run of whitespace, newlines included, into one space.
func collapse(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	if space {
		b.WriteByte(' ')
	}
	return b.String()
}

// Mark returns the snippet's text with each highlight wrapped in open and
// close, and an ellipsis where text was cut.
func (s Snippet) Mark(open, close string) string {
	var b strings.Builder
	if s.ClippedStart {
		b.WriteString("… ")
	}
	at := 0
	for _, h := range s.Highlights {
		b.WriteString(s.Text[at:h[0]])
		b.WriteString(open)
		b.WriteString(s.Text[h[0]:h[1]])
		b.WriteString(close)
		at = h[1]
	}
	b.WriteString(s.Text[at:])
	if s.ClippedEnd {
		b.WriteString(" …")
	}
	return b.String()
}
