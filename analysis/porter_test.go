package analysis

import (
	"bufio"
	"compress/gzip"
	"os"
	"strings"
	"testing"
)

// TestStemReferenceVocabulary checks every word of Martin Porter's reference
// vocabulary against his published output.
func TestStemReferenceVocabulary(t *testing.T) {
	f, err := os.Open("testdata/porter.tsv.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(zr)
	words, wrong := 0, 0
	for sc.Scan() {
		word, want, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			t.Fatalf("line %d has no tab: %q", words+1, sc.Text())
		}
		words++
		if got := Stem(word); got != want {
			wrong++
			if wrong <= 20 {
				t.Errorf("Stem(%q) = %q, want %q", word, got, want)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if words != 42603 {
		t.Fatalf("read %d words, want 42603", words)
	}
	if wrong > 0 {
		t.Fatalf("%d of %d words stemmed wrong", wrong, words)
	}
}

// The examples from Porter's paper, one or two per rule.
func TestStemPaperExamples(t *testing.T) {
	cases := map[string]string{
		"caresses": "caress", "ponies": "poni", "caress": "caress", "cats": "cat",
		"feed": "feed", "agreed": "agre", "plastered": "plaster", "bled": "bled",
		"motoring": "motor", "sing": "sing", "conflated": "conflat", "troubled": "troubl",
		"sized": "size", "hopping": "hop", "falling": "fall", "hissing": "hiss",
		"fizzed": "fizz", "failing": "fail", "filing": "file", "happy": "happi", "sky": "sky",
		"relational": "relat", "conditional": "condit", "rational": "ration",
		"valenci": "valenc", "digitizer": "digit", "conformabli": "conform",
		"radicalli": "radic", "differentli": "differ", "vileli": "vile",
		"analogousli": "analog", "vietnamization": "vietnam", "predication": "predic",
		"operator": "oper", "feudalism": "feudal", "decisiveness": "decis",
		"hopefulness": "hope", "callousness": "callous", "formaliti": "formal",
		"sensitiviti": "sensit", "sensibiliti": "sensibl", "triplicate": "triplic",
		"formative": "form", "formalize": "formal", "electriciti": "electr",
		"electrical": "electr", "hopeful": "hope", "goodness": "good",
		"revival": "reviv", "allowance": "allow", "inference": "infer", "airliner": "airlin",
		"adjustable": "adjust", "defensible": "defens", "irritant": "irrit",
		"replacement": "replac", "adjustment": "adjust", "dependent": "depend",
		"adoption": "adopt", "homologou": "homolog", "communism": "commun",
		"activate": "activ", "angulariti": "angular", "homologous": "homolog",
		"effective": "effect", "bowdlerize": "bowdler", "probate": "probat",
		"rate": "rate", "cease": "ceas", "controll": "control", "roll": "roll",
		"generalizations": "gener", "oscillators": "oscil",
	}
	for word, want := range cases {
		if got := Stem(word); got != want {
			t.Errorf("Stem(%q) = %q, want %q", word, got, want)
		}
	}
}

// The 1980 algorithm has no minimum length, so "is" loses its s like any
// other plural. The analyzer drops such words as stopwords before stemming.
func TestStemShortWords(t *testing.T) {
	cases := map[string]string{"": "", "a": "a", "s": "", "is": "i", "us": "u", "ay": "ai", "ox": "ox"}
	for word, want := range cases {
		if got := Stem(word); got != want {
			t.Errorf("Stem(%q) = %q, want %q", word, got, want)
		}
	}
}

func TestStemDoesNotChangeItsInput(t *testing.T) {
	word := "generalizations"
	_ = Stem(word)
	if word != "generalizations" {
		t.Fatal("Stem changed its argument")
	}
}
