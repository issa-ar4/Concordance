package ingest

import (
	"html"
	"regexp"
	"strings"
)

// Clean turns wikitext into plain text for indexing. It drops templates,
// references, tables, comments, files and categories, keeps the visible text
// of links, removes bold and italic quotes, list markers and heading marks,
// skips end-of-article sections such as References, and decodes HTML
// entities. The output keeps paragraph breaks as blank lines.
//
// The goal is good search text, not a faithful rendering: text that only a
// template would have produced (an infobox, a converted unit) is lost.
func Clean(wikitext string) string {
	s := commentRe.ReplaceAllString(wikitext, "")
	s = selfClosingRefRe.ReplaceAllString(s, "")
	for _, re := range droppedTagRes {
		s = re.ReplaceAllString(s, "")
	}
	s = removeNested(s, "{{", "}}")
	s = removeTables(s)
	s = replaceLinks(s)
	s = extLinkRe.ReplaceAllString(s, "$2")
	s = brRe.ReplaceAllString(s, " ")
	s = tagRe.ReplaceAllString(s, "")
	s = quoteRe.ReplaceAllString(s, "")
	s = magicWordRe.ReplaceAllString(s, "")
	s = cleanLines(s)
	return html.UnescapeString(s)
}

var (
	commentRe        = regexp.MustCompile(`(?s)<!--.*?(-->|$)`)
	selfClosingRefRe = regexp.MustCompile(`(?i)<ref\b[^>]*/>`)
	// Tags whose content is not article prose.
	droppedTagRes = []*regexp.Regexp{
		regexp.MustCompile(`(?is)<ref\b[^>]*>.*?</ref\s*>`),
		regexp.MustCompile(`(?is)<math\b[^>]*>.*?</math\s*>`),
		regexp.MustCompile(`(?is)<gallery\b[^>]*>.*?</gallery\s*>`),
		regexp.MustCompile(`(?is)<timeline\b[^>]*>.*?</timeline\s*>`),
		regexp.MustCompile(`(?is)<score\b[^>]*>.*?</score\s*>`),
		regexp.MustCompile(`(?is)<syntaxhighlight\b[^>]*>.*?</syntaxhighlight\s*>`),
	}
	// [http://example.com label] keeps the label (group 2); a bare
	// [http://example.com] goes.
	extLinkRe   = regexp.MustCompile(`\[((?:https?:)?//[^\s\]]+)(?:\s+([^\]]*))?\]`)
	brRe        = regexp.MustCompile(`(?i)<br\s*/?>`)
	tagRe       = regexp.MustCompile(`</?[a-zA-Z][^<>]*>`)
	quoteRe     = regexp.MustCompile(`'{2,5}`)
	magicWordRe = regexp.MustCompile(`__[A-Z]+__`)
	headingRe   = regexp.MustCompile(`^(={1,6})\s*(.*?)\s*={1,6}\s*$`)
	spacesRe    = regexp.MustCompile(`[ \t]+`)
)

// removeNested deletes every balanced open...close span, counting nesting,
// so a template inside a template goes with its parent. An unclosed span runs
// to the end of the text, which is what MediaWiki shows for broken markup.
func removeNested(s, open, close string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], open):
			depth++
			i += len(open)
		case depth > 0 && strings.HasPrefix(s[i:], close):
			depth--
			i += len(close)
		default:
			if depth == 0 {
				b.WriteByte(s[i])
			}
			i++
		}
	}
	return b.String()
}

// removeTables deletes {| ... |} tables, which may nest. Table markers only
// count at the start of a line (after optional spaces), as in MediaWiki.
func removeTables(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	depth := 0
	for _, line := range lines {
		t := strings.TrimLeft(line, " \t:")
		switch {
		case strings.HasPrefix(t, "{|"):
			depth++
		case depth > 0 && strings.HasPrefix(t, "|}"):
			depth--
		case depth == 0:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// Namespaces whose links do not show as text in the article.
var hiddenLinkPrefixes = []string{"file:", "image:", "category:", "media:"}

// replaceLinks turns [[Target|label]] into label and [[Target]] into
// Target. Links to files and categories and interlanguage links vanish. The
// caption of a file can itself contain links, so brackets are matched with a
// depth count rather than a regular expression.
func replaceLinks(s string) string {
	var b strings.Builder
	for {
		start := strings.Index(s, "[[")
		if start < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:start])
		end := matchingClose(s, start+2)
		if end < 0 {
			// Unclosed link: keep the rest as plain text without the brackets.
			b.WriteString(s[start+2:])
			return b.String()
		}
		b.WriteString(linkText(s[start+2 : end]))
		s = s[end+2:]
	}
}

// matchingClose returns the index of the "]]" that closes a "[[" whose
// content starts at from, or -1.
func matchingClose(s string, from int) int {
	depth := 1
	for i := from; i+1 < len(s); i++ {
		switch s[i : i+2] {
		case "[[":
			depth++
			i++
		case "]]":
			depth--
			if depth == 0 {
				return i
			}
			i++
		}
	}
	return -1
}

func linkText(inner string) string {
	target := inner
	if p := strings.IndexByte(inner, '|'); p >= 0 {
		target = inner[:p]
	}
	if hiddenLink(target) {
		return ""
	}
	if p := strings.IndexByte(inner, '|'); p >= 0 && p+1 < len(inner) {
		return replaceLinks(inner[p+1:])
	}
	// [[:Category:Foo]] is a visible link to a category page.
	return strings.TrimPrefix(strings.TrimSpace(target), ":")
}

func hiddenLink(target string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	if strings.HasPrefix(t, ":") {
		return false
	}
	for _, p := range hiddenLinkPrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	// Interlanguage links look like [[fr:Avril]] or [[simple:April]].
	if c := strings.IndexByte(t, ':'); c >= 2 && c <= 12 && isLangCode(t[:c]) {
		return true
	}
	return false
}

func isLangCode(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && r != '-' {
			return false
		}
	}
	return knownLangPrefix[s] || (len(s) <= 3 && !knownNamespace[s])
}

// A few long language codes, and short prefixes that are namespaces or
// interwiki projects rather than languages and should stay visible.
var (
	knownLangPrefix = map[string]bool{"simple": true, "zh-yue": true, "be-tarask": true}
	knownNamespace  = map[string]bool{"wp": true, "w": true}
)

// Sections that hold no article prose; everything from their heading to the
// next heading of the same or a higher level is skipped.
var skippedSections = map[string]bool{
	"references":      true,
	"notes":           true,
	"footnotes":       true,
	"sources":         true,
	"citations":       true,
	"bibliography":    true,
	"further reading": true,
	"external links":  true,
	"see also":        true,
	"related pages":   true,
	"other websites":  true, // Simple English Wikipedia's name for external links
}

// cleanLines handles line-level markup: headings, list and indent markers,
// horizontal rules and skipped sections. It also collapses runs of spaces
// and blank lines.
func cleanLines(s string) string {
	var out []string
	skipLevel := 0 // heading level of the section being skipped, 0 if none
	blank := true
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if m := headingRe.FindStringSubmatch(line); m != nil {
			level := len(m[1])
			if skipLevel > 0 && level > skipLevel {
				continue
			}
			skipLevel = 0
			title := strings.TrimSpace(spacesRe.ReplaceAllString(m[2], " "))
			if skippedSections[strings.ToLower(title)] {
				skipLevel = level
				continue
			}
			line = title
		} else if skipLevel > 0 {
			continue
		}
		if strings.HasPrefix(line, "----") {
			line = ""
		}
		line = strings.TrimLeft(line, "*#:;")
		line = strings.TrimSpace(spacesRe.ReplaceAllString(line, " "))
		if line == "" {
			if !blank {
				out = append(out, "")
			}
			blank = true
			continue
		}
		out = append(out, line)
		blank = false
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}
