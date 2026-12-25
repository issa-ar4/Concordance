package search

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/issa-ar4/concordance/analysis"
)

// The query language:
//
//	mercury planet          either word; articles with both rank higher
//	"tower of london"       the words in this order, stopword gaps kept
//	mercury AND venus       both
//	mercury OR venus        either (the same as leaving out the operator)
//	planet -dwarf           planet, but not in articles that mention dwarf
//	(mercury OR venus) AND atmosphere
//
// AND binds tighter than OR, so "a OR b AND c" means a OR (b AND c). AND and
// OR are operators only in capitals; in lower case they are ordinary words,
// and both are stopwords, so they drop out. A minus sign directly before a
// word, phrase or parenthesis excludes it. A group that holds only
// exclusions matches nothing, because there is nothing for it to subtract
// from. Unbalanced quotes and parentheses are closed at the end of the query
// rather than refused, since a search box shouldn't fail on a typo.

// Query is a parsed query.
type Query interface {
	fmt.Stringer
	// Terms lists every term the query looks for, excluded ones left out,
	// for highlighting.
	positiveTerms(out map[string]bool)
}

// TermQuery matches articles that hold one term.
type TermQuery struct{ Term string }

// PhraseQuery matches articles that hold a phrase.
type PhraseQuery struct{ Phrase Phrase }

// BoolQuery combines clauses. With Must set every Should clause has to
// match (AND); otherwise any one does (OR). An article that matches any
// MustNot clause is dropped either way.
type BoolQuery struct {
	Must    bool
	Should  []Query
	MustNot []Query
}

func (q TermQuery) String() string   { return q.Term }
func (q PhraseQuery) String() string { return q.Phrase.String() }

func (q BoolQuery) String() string {
	op := " OR "
	if q.Must {
		op = " AND "
	}
	parts := make([]string, 0, len(q.Should)+len(q.MustNot))
	for _, c := range q.Should {
		parts = append(parts, c.String())
	}
	s := strings.Join(parts, op)
	for _, c := range q.MustNot {
		s += " -" + c.String()
	}
	return "(" + strings.TrimSpace(s) + ")"
}

func (q TermQuery) positiveTerms(out map[string]bool) { out[q.Term] = true }
func (q PhraseQuery) positiveTerms(out map[string]bool) {
	for _, t := range q.Phrase.Terms {
		out[t] = true
	}
}
func (q BoolQuery) positiveTerms(out map[string]bool) {
	for _, c := range q.Should {
		c.positiveTerms(out)
	}
}

// HighlightTerms is the set of terms a snippet should mark for q.
func HighlightTerms(q Query) map[string]bool {
	out := map[string]bool{}
	if q != nil {
		q.positiveTerms(out)
	}
	return out
}

type tokenKind int

const (
	tWord tokenKind = iota
	tPhrase
	tOpen
	tClose
	tAnd
	tOr
	tEnd
)

type qtoken struct {
	kind tokenKind
	text string
	neg  bool // a minus sign came right before it
}

func lex(query string) []qtoken {
	var out []qtoken
	i := 0
	for i < len(query) {
		r, size := utf8.DecodeRuneInString(query[i:])
		if unicode.IsSpace(r) {
			i += size
			continue
		}
		neg := false
		if r == '-' && i+1 < len(query) {
			next, _ := utf8.DecodeRuneInString(query[i+1:])
			if !unicode.IsSpace(next) && next != '-' {
				neg = true
				i++
				r, size = next, utf8.RuneLen(next)
			}
		}
		switch r {
		case '"':
			end := strings.IndexByte(query[i+1:], '"')
			if end < 0 {
				out = append(out, qtoken{tPhrase, query[i+1:], neg})
				i = len(query)
			} else {
				out = append(out, qtoken{tPhrase, query[i+1 : i+1+end], neg})
				i += end + 2
			}
		case '(':
			out = append(out, qtoken{tOpen, "(", neg})
			i += size
		case ')':
			out = append(out, qtoken{tClose, ")", false})
			i += size
		default:
			start := i
			for i < len(query) {
				c, n := utf8.DecodeRuneInString(query[i:])
				if unicode.IsSpace(c) || c == '"' || c == '(' || c == ')' {
					break
				}
				i += n
			}
			word := query[start:i]
			switch {
			case word == "AND" && !neg:
				out = append(out, qtoken{tAnd, word, false})
			case word == "OR" && !neg:
				out = append(out, qtoken{tOr, word, false})
			default:
				out = append(out, qtoken{tWord, word, neg})
			}
		}
	}
	return append(out, qtoken{kind: tEnd})
}

// Parse turns query text into a Query, analyzing words and phrases with a
// the way documents are analyzed. It returns nil when nothing searchable is
// left, for example a query of only stopwords.
func Parse(a analysis.Analyzer, query string) Query {
	p := &parser{a: a, toks: lex(query)}
	q := p.or()
	// Stray closing parentheses: keep going so the rest of the query counts.
	for p.peek().kind != tEnd {
		p.pos++
		q = orOf(q, p.or())
	}
	return q
}

type parser struct {
	a    analysis.Analyzer
	toks []qtoken
	pos  int
}

func (p *parser) peek() qtoken { return p.toks[p.pos] }

// or := and (OR? and)*. A missing operator means OR.
func (p *parser) or() Query {
	var should, mustNot []Query
	for {
		switch p.peek().kind {
		case tEnd, tClose:
			return group(false, should, mustNot)
		case tOr, tAnd:
			p.pos++ // an operator with nothing before it is ignored
			continue
		}
		q, neg := p.and()
		if q != nil {
			if neg {
				mustNot = append(mustNot, q)
			} else {
				should = append(should, q)
			}
		}
		if p.peek().kind == tOr {
			p.pos++
		}
	}
}

// and := unary (AND unary)*. Exclusions inside an AND chain belong to it.
// It reports whether the whole chain is a single excluded clause, which the
// enclosing OR then subtracts.
func (p *parser) and() (Query, bool) {
	var must, mustNot []Query
	first, firstNeg := p.unary()
	if p.peek().kind != tAnd {
		return first, firstNeg
	}
	add := func(q Query, neg bool) {
		if q == nil {
			return
		}
		if neg {
			mustNot = append(mustNot, q)
		} else {
			must = append(must, q)
		}
	}
	add(first, firstNeg)
	for p.peek().kind == tAnd {
		p.pos++
		if k := p.peek().kind; k == tEnd || k == tClose || k == tOr {
			break
		}
		add(p.unary())
	}
	return group(true, must, mustNot), false
}

func (p *parser) unary() (Query, bool) {
	t := p.peek()
	p.pos++
	switch t.kind {
	case tOpen:
		q := p.or()
		if p.peek().kind == tClose {
			p.pos++
		}
		return q, t.neg
	case tPhrase:
		return p.phrase(t.text), t.neg
	case tWord:
		// A word the analyzer splits ("e-mail", "U.S.A") is a phrase of its parts.
		return p.phrase(t.text), t.neg
	}
	return nil, false
}

func (p *parser) phrase(text string) Query {
	ph := ParsePhrase(p.a, text)
	switch len(ph.Terms) {
	case 0:
		return nil
	case 1:
		return TermQuery{ph.Terms[0]}
	}
	return PhraseQuery{ph}
}

// group builds a BoolQuery, flattening a group of one positive clause and
// dropping repeats, so "planet planet" scores like "planet".
func group(must bool, should, mustNot []Query) Query {
	should, mustNot = dedupe(should), dedupe(mustNot)
	if len(should) == 0 {
		if len(mustNot) == 0 {
			return nil
		}
		return BoolQuery{Must: must, MustNot: mustNot}
	}
	if len(should) == 1 && len(mustNot) == 0 {
		return should[0]
	}
	return BoolQuery{Must: must, Should: should, MustNot: mustNot}
}

func dedupe(qs []Query) []Query {
	seen := map[string]bool{}
	out := qs[:0]
	for _, q := range qs {
		if k := q.String(); !seen[k] {
			seen[k] = true
			out = append(out, q)
		}
	}
	return out
}

func orOf(a, b Query) Query {
	var qs []Query
	for _, q := range []Query{a, b} {
		if q != nil {
			qs = append(qs, q)
		}
	}
	return group(false, qs, nil)
}
