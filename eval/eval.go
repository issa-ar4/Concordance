// Package eval measures how well each search mode finds the article that
// answers a question.
//
// The questions come from Google's Natural Questions, whose examples pair a
// real search query with the Wikipedia article a person judged to answer
// it, or from a small hand-written set in the same spirit. A question's
// article is found in the index by title. Each question has one right
// article, so Recall@10 is the share of questions whose article is in the
// top 10, and MRR@10 averages 1/rank over the questions, counting 0 when
// the article is below 10. Questions whose article isn't in the index
// can't be scored and are counted separately: Simple English Wikipedia
// lacks many of the articles Natural Questions points at.
package eval

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/issa-ar4/concordance/hybrid"
	"github.com/issa-ar4/concordance/search"
)

// Question is one query and the title of the article that answers it.
type Question struct {
	Text  string
	Title string
}

// nqExample holds the fields used from a Natural Questions example: the
// full release has document_title, the simplified one only document_url.
type nqExample struct {
	QuestionText  string `json:"question_text"`
	DocumentTitle string `json:"document_title"`
	DocumentURL   string `json:"document_url"`
}

// maxLine allows for full Natural Questions examples, which carry the
// whole article's HTML and can run to megabytes.
const maxLine = 64 << 20

// LoadNQ reads Natural Questions examples, one JSON object per line,
// gzipped or not. An example without a question or a title is skipped.
func LoadNQ(r io.Reader) ([]Question, error) {
	br := bufio.NewReaderSize(r, 1<<16)
	if head, _ := br.Peek(2); bytes.Equal(head, []byte{0x1f, 0x8b}) {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, err
		}
		defer func() { _ = gz.Close() }()
		br = bufio.NewReaderSize(gz, 1<<16)
	}
	sc := bufio.NewScanner(br)
	sc.Buffer(make([]byte, 1<<20), maxLine)
	var out []Question
	for line := 1; sc.Scan(); line++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var ex nqExample
		if err := json.Unmarshal(sc.Bytes(), &ex); err != nil {
			return nil, fmt.Errorf("eval: line %d: %w", line, err)
		}
		title := ex.DocumentTitle
		if title == "" {
			title = titleFromURL(ex.DocumentURL)
		}
		if q := strings.TrimSpace(ex.QuestionText); q != "" && title != "" {
			out = append(out, Question{Text: q, Title: title})
		}
	}
	return out, sc.Err()
}

// titleFromURL pulls the article title out of a Wikipedia URL, either
// /wiki/Title or /w/index.php?title=Title&oldid=..., the form Natural
// Questions uses.
func titleFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if t := u.Query().Get("title"); t != "" {
		return t
	}
	if rest, ok := strings.CutPrefix(u.Path, "/wiki/"); ok {
		return rest
	}
	return ""
}

// LoadTSV reads a hand-written set: one "question<TAB>article title" per
// line. Blank lines and lines starting with # are ignored.
func LoadTSV(r io.Reader) ([]Question, error) {
	sc := bufio.NewScanner(r)
	var out []Question
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		q, title, ok := strings.Cut(text, "\t")
		q, title = strings.TrimSpace(q), strings.TrimSpace(title)
		if !ok || q == "" || title == "" {
			return nil, fmt.Errorf("eval: line %d: want a question, a tab and a title", line)
		}
		out = append(out, Question{Text: q, Title: title})
	}
	return out, sc.Err()
}

// NormalizeTitle puts a title in the form Wikipedia compares them in:
// NFC, underscores as spaces, runs of spaces collapsed, and the first
// letter upper case, since MediaWiki ignores its case.
func NormalizeTitle(t string) string {
	t = norm.NFC.String(strings.ReplaceAll(t, "_", " "))
	t = strings.Join(strings.Fields(t), " ")
	r, size := utf8.DecodeRuneInString(t)
	if r == utf8.RuneError {
		return t
	}
	return string(unicode.ToUpper(r)) + t[size:]
}

// Titles maps every article in the index, by normalized title, to its ID.
func Titles(s *search.Searcher) map[string]uint64 {
	out := map[string]uint64{}
	for _, x := range s.Segments {
		for d := 0; d < x.Docs(); d++ {
			out[NormalizeTitle(x.Stored(uint32(d)).Title)] = x.ID(uint32(d))
		}
	}
	return out
}

// Judged is a question whose article is in the index, with that article's
// ID and, for the vector and hybrid modes, the question's vector.
type Judged struct {
	Question
	Target uint64
	Vector []float32
}

// Match keeps the questions whose article the index holds, and reports
// how many it dropped.
func Match(qs []Question, titles map[string]uint64) (kept []Judged, missing int) {
	for _, q := range qs {
		if id, ok := titles[NormalizeTitle(q.Title)]; ok {
			kept = append(kept, Judged{Question: q, Target: id})
		} else {
			missing++
		}
	}
	return kept, missing
}

// Score is one mode's result over a question set.
type Score struct {
	Mode      hybrid.Mode
	Questions int
	Found     int // questions whose article is in the top K
	RecallAtK float64
	MRRAtK    float64
	// Misses lists up to ten questions the mode didn't find, for a look at
	// what goes wrong.
	Misses []Judged
}

// K is the cutoff both metrics use.
const K = 10

// ErrNoVectors means vector or hybrid mode was asked for without question
// vectors.
var ErrNoVectors = errors.New("eval: vector and hybrid modes need a vector for every question")

// Evaluate runs every question in each mode and scores where its article
// landed.
func Evaluate(e *hybrid.Engine, qs []Judged, modes []hybrid.Mode) ([]Score, error) {
	var out []Score
	for _, m := range modes {
		if m != hybrid.ModeBM25 {
			for _, q := range qs {
				if q.Vector == nil {
					return nil, ErrNoVectors
				}
			}
		}
		s := Score{Mode: m, Questions: len(qs)}
		var rr float64
		for _, q := range qs {
			hits, err := e.Search(m, q.Text, q.Vector, K)
			if err != nil {
				return nil, fmt.Errorf("eval: %s on %q: %w", m, q.Text, err)
			}
			rank := 0
			for i, h := range hits {
				if h.ID == q.Target {
					rank = i + 1
					break
				}
			}
			if rank > 0 {
				s.Found++
				rr += 1 / float64(rank)
			} else if len(s.Misses) < 10 {
				s.Misses = append(s.Misses, q)
			}
		}
		if len(qs) > 0 {
			s.RecallAtK = float64(s.Found) / float64(len(qs))
			s.MRRAtK = rr / float64(len(qs))
		}
		out = append(out, s)
	}
	return out, nil
}

// Table is the scores as a Markdown table, best Recall@10 first.
func Table(scores []Score) string {
	sorted := append([]Score(nil), scores...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].RecallAtK > sorted[j].RecallAtK })
	var b strings.Builder
	fmt.Fprintf(&b, "| mode | questions | Recall@%d | MRR@%d |\n|---|---|---|---|\n", K, K)
	for _, s := range sorted {
		fmt.Fprintf(&b, "| %s | %d | %.4f | %.4f |\n", s.Mode, s.Questions, s.RecallAtK, s.MRRAtK)
	}
	return b.String()
}
