// Package analysis turns text into the terms the index stores: it splits
// text into tokens, normalizes them, and drops stopwords.
package analysis

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MaxTokenLen is the longest token kept, in runes. Longer runs are almost
// always junk left over from markup (long URLs, base64, run-together digits),
// and they would only bloat the term dictionary.
const MaxTokenLen = 64

// Token is one term and where it came from.
type Token struct {
	Term string // normalized form, as stored in the index
	Pos  int    // position in the token stream, counting stopwords
	// Start and End are byte offsets of the original text, for snippets.
	Start, End int
}

// Tokenize splits text into normalized tokens. It keeps every token,
// stopwords included; Analyzer decides what to drop.
//
// A token is a run of letters, digits and combining marks, with three
// exceptions that keep common written forms whole:
//   - an apostrophe between letters joins them ("don't" becomes "dont"), and
//     a trailing possessive "'s" is dropped ("Einstein's" becomes "einstein");
//   - a period or comma between digits joins them ("3.14", "1,000" becomes
//     "1000");
//   - single letters separated by periods are an acronym ("U.S.A." becomes
//     "usa").
//
// Each Han, Hiragana or Katakana character is a token of its own, since those
// scripts don't put spaces between words.
func Tokenize(text string) []Token {
	var tokens []Token
	pos := 0
	emit := func(start, end int) {
		term := Normalize(trimPossessive(text[start:end]))
		if term == "" || utf8.RuneCountInString(term) > MaxTokenLen {
			return
		}
		tokens = append(tokens, Token{Term: term, Pos: pos, Start: start, End: end})
		pos++
	}

	i := 0
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if isIdeograph(r) {
			emit(i, i+size)
			i += size
			continue
		}
		if !isWordRune(r) {
			i += size
			continue
		}
		start := i
		if end, ok := acronymEnd(text, i); ok {
			emit(start, end)
			i = end
			continue
		}
		i = wordEnd(text, i)
		emit(start, i)
	}
	return tokens
}

// wordEnd returns the end of the word starting at i.
func wordEnd(text string, i int) int {
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if isWordRune(r) && !isIdeograph(r) {
			i += size
			continue
		}
		prev, _ := utf8.DecodeLastRuneInString(text[:i])
		next, _ := utf8.DecodeRuneInString(text[i+size:])
		switch {
		case isApostrophe(r) && unicode.IsLetter(prev) && unicode.IsLetter(next) && !isIdeograph(next):
			i += size
		case (r == '.' || r == ',') && unicode.IsDigit(prev) && unicode.IsDigit(next):
			i += size
		default:
			return i
		}
	}
	return i
}

// acronymEnd reports whether an acronym like "U.S." or "e.g." starts at i: two
// or more single letters, each followed by a period. It returns where the
// acronym ends, after its last period.
func acronymEnd(text string, i int) (int, bool) {
	letters := 0
	for {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !unicode.IsLetter(r) || isIdeograph(r) || i+size >= len(text) || text[i+size] != '.' {
			break
		}
		letters++
		i += size + 1
	}
	return i, letters >= 2
}

// Normalize maps a raw token to its indexed form: compatibility forms are
// unified (NFKC turns "ﬁ" into "fi" and full-width "Ａ" into "A"), the token
// is lowercased, accents are removed, and anything that isn't a letter, digit
// or decimal point is dropped.
func Normalize(s string) string {
	s = strings.ToLower(norm.NFKC.String(s))
	s = norm.NFD.String(s)

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Mn, r):
			// combining accent from the decomposition: drop it
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if f, ok := fold[r]; ok {
				b.WriteString(f)
			} else {
				b.WriteRune(r)
			}
		case r == '.':
			// Keep a decimal point; drop the periods of an acronym.
			if last, _ := utf8.DecodeLastRuneInString(b.String()); unicode.IsDigit(last) {
				b.WriteRune(r)
			}
		}
	}
	return norm.NFC.String(b.String())
}

// fold covers letters that carry their "accent" as part of the letter rather
// than as a separate mark, so NFD can't split them off.
var fold = map[rune]string{
	'ø': "o", 'ł': "l", 'đ': "d", 'ħ': "h", 'ı': "i",
	'æ': "ae", 'œ': "oe", 'ß': "ss", 'þ': "th", 'ð': "d",
}

// trimPossessive drops a trailing "'s", so "Einstein's" indexes as "einstein".
func trimPossessive(word string) string {
	for _, suffix := range []string{"'s", "'S", "\u2019s", "\u2019S"} {
		if strings.HasSuffix(word, suffix) {
			return word[:len(word)-len(suffix)]
		}
	}
	return word
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func isApostrophe(r rune) bool {
	return r == '\'' || r == '\u2019'
}

func isIdeograph(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
}
