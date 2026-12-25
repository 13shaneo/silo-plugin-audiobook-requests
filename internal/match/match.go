// Package match decides whether two services mean the same book. It compares
// titles and authors, since Chaptarr and Silo don't always know an Audible ID.
package match

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Same reports whether a book found elsewhere is the wanted one. The titles
// must be equal, with or without the wanted book's subtitle, once punctuation,
// accents and notes in parentheses are gone. The books must share an author.
// It is strict because a wrong match downloads the wrong book.
func Same(title, subtitle string, authors []string, foundTitle string, foundAuthors []string) bool {
	return sameTitle(title, subtitle, foundTitle) && sameAuthor(authors, foundAuthors)
}

func sameTitle(title, subtitle, found string) bool {
	want, got := key(title), key(found)
	if want == "" || got == "" {
		return false
	}
	return want == got || subtitle != "" && key(title+" "+subtitle) == got
}

func sameAuthor(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if kx, ky := nameKey(x), nameKey(y); kx != "" && kx == ky {
				return true
			}
		}
	}
	return false
}

// notes are remarks such as "(Unabridged)" or "(Dune, #1)".
var notes = regexp.MustCompile(`\s*[(\[][^)\]]*[)\]]`)

// words lowercases s and splits it on everything but letters and digits.
func words(s string) []string {
	s = strings.NewReplacer("'", "", "’", "", "&", " and ").Replace(s)
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case unicode.IsLetter(r), unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Fields(b.String())
}

func key(title string) string {
	w := words(notes.ReplaceAllString(title, ""))
	if len(w) > 1 && (w[0] == "the" || w[0] == "a" || w[0] == "an") {
		w = w[1:]
	}
	return strings.Join(w, " ")
}

// nameKey ignores word order, so "Herbert, Frank" is "Frank Herbert", and
// joins initials, so "J. R. R. Tolkien" is "J.R.R. Tolkien" and "JRR Tolkien".
func nameKey(name string) string {
	var out []string
	initials := ""
	flush := func() {
		if initials != "" {
			out = append(out, initials)
			initials = ""
		}
	}
	for _, w := range words(name) {
		if len([]rune(w)) == 1 {
			initials += w
			continue
		}
		flush()
		out = append(out, w)
	}
	flush()
	slices.Sort(out)
	return strings.Join(out, " ")
}
