package ingest

import (
	"io"
	"net/url"
	"regexp"
	"strings"
)

// DefaultBaseURL is where Simple English Wikipedia serves its articles.
const DefaultBaseURL = "https://simple.wikipedia.org/wiki/"

// Record is one cleaned article, ready to index.
type Record struct {
	DocID int64  `json:"doc_id"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
}

// Stats counts what happened to every page in a dump.
type Stats struct {
	Pages          int `json:"pages"`
	NonArticle     int `json:"non_article"`
	Redirects      int `json:"redirects"`
	Disambiguation int `json:"disambiguation"`
	Empty          int `json:"empty"`
	Records        int `json:"records"`
}

// disambigRe matches the templates that mark a disambiguation page on
// English and Simple English Wikipedia. Template names are case-insensitive
// in their first letter, and editors write them with stray spaces.
var disambigRe = regexp.MustCompile(`(?i)\{\{\s*(` +
	`disambig(uation)?|disamb|dab|` +
	`(hn|geo|school|number|letter-number comb|math)dis(ambig)?|` +
	`(human name|geographic|place name|species latin name) disambiguation` +
	`)\s*(\||\}\})`)

// IsDisambiguation reports whether a page is a disambiguation page: a list
// of links to other articles rather than an article of its own.
func IsDisambiguation(title, wikitext string) bool {
	if strings.HasSuffix(title, "(disambiguation)") {
		return true
	}
	return disambigRe.MatchString(wikitext)
}

// ArticleURL builds the article's address from a base such as
// DefaultBaseURL. MediaWiki writes spaces in titles as underscores.
func ArticleURL(base, title string) string {
	path := strings.ReplaceAll(title, " ", "_")
	return base + url.PathEscape(path)
}

// ReadRecords streams a dump and calls fn with one Record per article. It
// skips non-article namespaces, redirects, disambiguation pages, and pages
// that are empty once cleaned. The returned Stats count every page, even
// when an error stops the walk early.
func ReadRecords(r io.Reader, baseURL string, fn func(Record) error) (Stats, error) {
	var st Stats
	err := ReadPages(r, func(p Page) error {
		st.Pages++
		switch {
		case p.NS != 0:
			st.NonArticle++
			return nil
		case p.Redirect:
			st.Redirects++
			return nil
		case IsDisambiguation(p.Title, p.Text):
			st.Disambiguation++
			return nil
		}
		text := Clean(p.Text)
		if strings.TrimSpace(text) == "" {
			st.Empty++
			return nil
		}
		st.Records++
		return fn(Record{
			DocID: p.ID,
			Title: p.Title,
			URL:   ArticleURL(baseURL, p.Title),
			Text:  text,
		})
	})
	return st, err
}
