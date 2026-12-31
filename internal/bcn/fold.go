package bcn

import (
	"strings"
	"unicode"
)

// foldRune lowers a rune and drops the accent of vowels, so "articulo" finds
// "Artículo". The ñ stays: "ano" and "año" are different words.
func foldRune(r rune) rune {
	switch r = unicode.ToLower(r); r {
	case 'á', 'à', 'â', 'ä', 'ã':
		return 'a'
	case 'é', 'è', 'ê', 'ë':
		return 'e'
	case 'í', 'ì', 'î', 'ï':
		return 'i'
	case 'ó', 'ò', 'ô', 'ö', 'õ':
		return 'o'
	case 'ú', 'ù', 'û', 'ü':
		return 'u'
	case '°': // degree sign, used for the ordinal: 1° and 1º
		return 'º'
	}
	return r
}

// fold prepares text for matching: foldRune plus every run of whitespace as
// one space, so a phrase that crosses a line break still matches.
func fold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(foldRune(r))
	}
	return b.String()
}

// unfoldRange converts the rune range [start,end) of fold(s) to the rune
// range of s that produced it.
func unfoldRange(s string, start, end int) (from, to int) {
	folded, space := 0, false
	i := -1
	for _, r := range s {
		i++
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && folded > 0 {
			folded++
		}
		space = false
		if folded <= start {
			from = i
		}
		if folded < end {
			to = i + 1
		}
		folded++
	}
	return from, to
}
