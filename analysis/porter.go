package analysis

// Stem reduces an English word to its Porter stem, so "connected",
// "connecting" and "connection" all index as "connect". It is the algorithm
// exactly as Martin Porter published it in 1980, without the tweaks some
// later versions add (such as leaving short words alone), and it is tested
// against the reference vocabulary of 42,603 words and their stems.
//
// The word should be lowercase ASCII; other bytes count as consonants.
func Stem(word string) string {
	s := stemmer{b: []byte(word), k: len(word) - 1}
	if s.k < 0 {
		return word
	}
	s.step1ab()
	if s.k > 0 {
		s.step1c()
		s.step2()
		s.step3()
		s.step4()
		s.step5()
	}
	return string(s.b[:s.k+1])
}

// stemmer holds a word being stemmed. b[0:k+1] is the current word. j is
// set by ends to the index just before a matched suffix, and is where the
// measure m stops counting.
type stemmer struct {
	b    []byte
	k, j int
}

// cons reports whether b[i] is a consonant. A 'y' is a consonant at the
// start of a word or after a vowel, and a vowel after a consonant.
func (s *stemmer) cons(i int) bool {
	switch s.b[i] {
	case 'a', 'e', 'i', 'o', 'u':
		return false
	case 'y':
		return i == 0 || !s.cons(i-1)
	}
	return true
}

// m is the measure of b[0:j+1]: writing the word as [C](VC)^m[V], where C and
// V are runs of consonants and vowels, it returns m.
func (s *stemmer) m() int {
	n, i := 0, 0
	for ; ; i++ {
		if i > s.j {
			return n
		}
		if !s.cons(i) {
			break
		}
	}
	i++
	for {
		for ; ; i++ {
			if i > s.j {
				return n
			}
			if s.cons(i) {
				break
			}
		}
		i++
		n++
		for ; ; i++ {
			if i > s.j {
				return n
			}
			if !s.cons(i) {
				break
			}
		}
		i++
	}
}

// vowelInStem reports whether b[0:j+1] has a vowel.
func (s *stemmer) vowelInStem() bool {
	for i := 0; i <= s.j; i++ {
		if !s.cons(i) {
			return true
		}
	}
	return false
}

// doubleC reports whether b[i-1:i+1] is a doubled consonant.
func (s *stemmer) doubleC(i int) bool {
	return i >= 1 && s.b[i] == s.b[i-1] && s.cons(i)
}

// cvc reports whether b[i-2:i+1] is consonant, vowel, consonant and the last
// consonant isn't w, x or y. It decides when a short word gets its "e" back:
// hop(e), hope; cav(e), cave.
func (s *stemmer) cvc(i int) bool {
	if i < 2 || !s.cons(i) || s.cons(i-1) || !s.cons(i-2) {
		return false
	}
	switch s.b[i] {
	case 'w', 'x', 'y':
		return false
	}
	return true
}

// ends reports whether the word ends with suffix, and if so sets j to the
// index before it.
func (s *stemmer) ends(suffix string) bool {
	n := len(suffix)
	if n > s.k+1 || string(s.b[s.k+1-n:s.k+1]) != suffix {
		return false
	}
	s.j = s.k - n
	return true
}

// setTo replaces everything after j with to.
func (s *stemmer) setTo(to string) {
	s.b = append(s.b[:s.j+1], to...)
	s.k = s.j + len(to)
}

// r replaces the matched suffix with to if the stem before it has m > 0.
func (s *stemmer) r(to string) {
	if s.m() > 0 {
		s.setTo(to)
	}
}

// step1ab removes plurals and -ed or -ing:
// caresses → caress, ponies → poni, cats → cat, feed → feed, agreed → agree,
// plastered → plaster, motoring → motor, hopping → hop, filing → file.
func (s *stemmer) step1ab() {
	if s.b[s.k] == 's' {
		switch {
		case s.ends("sses"):
			s.k -= 2
		case s.ends("ies"):
			s.setTo("i")
		case s.k == 0 || s.b[s.k-1] != 's':
			s.k--
		}
	}
	if s.ends("eed") {
		if s.m() > 0 {
			s.k--
		}
		return
	}
	hasSuffix := s.ends("ed") || s.ends("ing")
	if !hasSuffix || !s.vowelInStem() {
		return
	}
	s.k = s.j
	switch {
	case s.ends("at"):
		s.setTo("ate")
	case s.ends("bl"):
		s.setTo("ble")
	case s.ends("iz"):
		s.setTo("ize")
	case s.doubleC(s.k):
		s.k--
		switch s.b[s.k] {
		case 'l', 's', 'z':
			s.k++
		}
	case s.m() == 1 && s.cvc(s.k):
		s.setTo("e")
	}
}

// step1c turns a final y into i when the stem has a vowel: happy → happi.
func (s *stemmer) step1c() {
	if s.ends("y") && s.vowelInStem() {
		s.b[s.k] = 'i'
	}
}

// replaceFirst finds the first rule whose suffix the word ends with and
// applies it if m > 0. Only the first match counts, even if m is too small
// to apply it.
func (s *stemmer) replaceFirst(rules [][2]string) {
	for _, rule := range rules {
		if s.ends(rule[0]) {
			s.r(rule[1])
			return
		}
	}
}

// step2Rules are keyed by the second-to-last letter, as in the reference.
var step2Rules = map[byte][][2]string{
	'a': {{"ational", "ate"}, {"tional", "tion"}},
	'c': {{"enci", "ence"}, {"anci", "ance"}},
	'e': {{"izer", "ize"}},
	'l': {{"abli", "able"}, {"alli", "al"}, {"entli", "ent"}, {"eli", "e"}, {"ousli", "ous"}},
	'o': {{"ization", "ize"}, {"ation", "ate"}, {"ator", "ate"}},
	's': {{"alism", "al"}, {"iveness", "ive"}, {"fulness", "ful"}, {"ousness", "ous"}},
	't': {{"aliti", "al"}, {"iviti", "ive"}, {"biliti", "ble"}},
}

// step2 maps double suffixes to single ones: relational → relate,
// conditional → condition, digitizer → digitize.
func (s *stemmer) step2() {
	s.replaceFirst(step2Rules[s.b[s.k-1]])
}

// step3Rules are keyed by the last letter.
var step3Rules = map[byte][][2]string{
	'e': {{"icate", "ic"}, {"ative", ""}, {"alize", "al"}},
	'i': {{"iciti", "ic"}},
	'l': {{"ical", "ic"}, {"ful", ""}},
	's': {{"ness", ""}},
}

// step3 handles -ic-, -full, -ness and the like: triplicate → triplic,
// formative → form, hopeful → hope, goodness → good.
func (s *stemmer) step3() {
	s.replaceFirst(step3Rules[s.b[s.k]])
}

// step4Suffixes are keyed by the second-to-last letter.
var step4Suffixes = map[byte][]string{
	'a': {"al"},
	'c': {"ance", "ence"},
	'e': {"er"},
	'i': {"ic"},
	'l': {"able", "ible"},
	'n': {"ant", "ement", "ment", "ent"},
	's': {"ism"},
	't': {"ate", "iti"},
	'u': {"ous"},
	'v': {"ive"},
	'z': {"ize"},
}

// step4 removes -ant, -ence and the like when m > 1: revival → reviv,
// adjustable → adjust, adoption → adopt.
func (s *stemmer) step4() {
	matched := false
	if s.b[s.k-1] == 'o' {
		// -ion goes only after s or t; otherwise -ou is tried.
		matched = s.ends("ion") && s.j >= 0 && (s.b[s.j] == 's' || s.b[s.j] == 't') || s.ends("ou")
	} else {
		for _, suffix := range step4Suffixes[s.b[s.k-1]] {
			if s.ends(suffix) {
				matched = true
				break
			}
		}
	}
	if matched && s.m() > 1 {
		s.k = s.j
	}
}

// step5 removes a final -e when m > 1, or when m = 1 and the stem isn't
// consonant-vowel-consonant, and turns -ll into -l when m > 1:
// probate → probat, rate → rate, controll → control.
func (s *stemmer) step5() {
	s.j = s.k
	if s.b[s.k] == 'e' {
		if a := s.m(); a > 1 || a == 1 && !s.cvc(s.k-1) {
			s.k--
		}
	}
	if s.b[s.k] == 'l' && s.doubleC(s.k) && s.m() > 1 {
		s.k--
	}
}
