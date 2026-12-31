// This file centralizes every piece of "garbage" that Contraloría responses
// carry, so the sanitizer never deals with magic strings or raw rune
// literals. Duplicated from internal/bcn/garbage.go to avoid cgr -> bcn
// dependency — keep the two in sync when adding new garbage.
package cgr

import "regexp"

const (
	// nbspRune is the non-breaking space (&nbsp;, U+00A0). CGR uses it as
	// visual indentation and inside documento_completo (e.g. "N°  E179593").
	nbspRune = '\u00a0'
	// enspRune is the en-space (&ensp;, U+2002) variant.
	enspRune = '\u2002'
	// emspRune is the em-space (&emsp;, U+2003) variant.
	emspRune = '\u2003'
	// zeroWidthSpaceRune is U+200B, occasionally embedded in CGR text.
	zeroWidthSpaceRune = '\u200b'
	// bomRune is the byte-order mark (U+FEFF) sometimes embedded in responses.
	bomRune = '\ufeff'
	// controlMin and controlMax delimit the C0 control block. The sanitizer
	// removes it, keeping only newline, tab and carriage return.
	controlMin = '\u0000'
	controlMax = '\u001f'
)

// spacesToNormalize lists every whitespace rune that must become a plain
// space before the text reaches the LLM.
var spacesToNormalize = []rune{nbspRune, enspRune, emspRune}

// zeroWidthChars lists invisible runes that are dropped entirely.
var zeroWidthChars = []rune{zeroWidthSpaceRune, bomRune}

// Marks left in place of block tags until the runs are merged. Private-use
// runes: CGR text does not contain them.
const (
	lineMark      = '\ue000'
	blockMark     = '\ue001'
	paragraphMark = '\ue002'
)

// breaksRe matches a run of marks with the whitespace around it.
var breaksRe = regexp.MustCompile("[\\s\u00a0]*[\ue000-\ue002][\\s\u00a0\ue000-\ue002]*")

// tagRe matches the XML prolog and HTML tags by name. Other text between
// angle brackets ("< 5 UTM y plazo >") is content.
var tagRe = regexp.MustCompile(`(?i)<[/?!]?(xml|html|head|body|title|meta|link|a|abbr|address|area|article|b|base|big|blockquote|br|caption|center|cite|code|col|colgroup|dd|del|div|dl|dt|em|figure|font|footer|form|h[1-6]|header|hr|i|img|input|ins|label|li|map|nav|ol|p|pre|resumen|s|section|small|span|strike|strong|style|sub|sup|table|tbody|td|tfoot|th|thead|tr|tt|u|ul|var|[a-z]+:[a-z]+)(?:\s[^<>]*)?[/?]?>`)
