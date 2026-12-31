package cgr

import (
	"html"
	"slices"
	"strings"
)

// SanitizeTexto turns any CGR text field into readable plain text: removes
// HTML tags, decodes entities and normalizes whitespace. Table cells, lines
// and paragraphs stay separated ("100</td><td>200" is not "100200").
//
// Tags are removed before and after decoding, because CGR also sends encoded
// tags. Only real HTML tags are removed: "< 5 UTM y plazo >" is content.
func SanitizeTexto(raw string) string {
	s := markTags(raw)
	s = markTags(html.UnescapeString(s))
	return normalize(breaksRe.ReplaceAllStringFunc(s, resolveBreaks))
}

// SanitizeLinea is SanitizeTexto for fields shown in one line.
func SanitizeLinea(raw string) string {
	return strings.Join(strings.Fields(SanitizeTexto(raw)), " ")
}

// markTags replaces each tag with the separation it implies.
func markTags(s string) string {
	return tagRe.ReplaceAllStringFunc(s, func(tag string) string {
		name := strings.ToLower(tagRe.FindStringSubmatch(tag)[1])
		switch name {
		case "td", "th":
			return " "
		case "br":
			return string(lineMark)
		case "p", "h1", "h2", "h3", "h4", "h5", "h6", "table":
			return string(paragraphMark)
		case "div", "tr", "li", "ul", "ol", "hr", "blockquote", "center", "title", "body":
			return string(blockMark)
		}
		return ""
	})
}

// resolveBreaks merges a run of marks into one line break or one paragraph
// break, so nested closing and opening tags do not pile up blank lines.
func resolveBreaks(run string) string {
	if strings.ContainsRune(run, paragraphMark) || strings.Count(run, string(lineMark)) > 1 {
		return "\n\n"
	}
	return "\n"
}

// normalize is the single-pass state machine that strips the garbage defined
// in garbage.go:
//
//   - spacesToNormalize runes become a plain space
//   - zeroWidthChars and C0 control runes are dropped
//   - consecutive spaces collapse (pending-space technique)
//   - trailing whitespace per line is dropped (spaces before \n)
//   - leading whitespace at line start is dropped
//
// Quotes and links are preserved — they are content, not garbage.
func normalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	atLineStart := true
	newlineRun := 0
	for _, r := range s {
		switch {
		case isSpaceToNormalize(r):
			r = ' '
		case isZeroWidth(r):
			continue
		case isControl(r):
			continue
		}
		if r == ' ' {
			pendingSpace = true
			continue
		}
		if r == '\n' {
			pendingSpace = false // trim trailing whitespace per line
			atLineStart = true
			// Collapse runs of 3+ newlines to at most 2.
			if newlineRun < 2 {
				b.WriteRune(r)
			}
			newlineRun++
			continue
		}
		if pendingSpace && !atLineStart {
			b.WriteByte(' ')
		}
		pendingSpace = false
		atLineStart = false
		newlineRun = 0
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func isSpaceToNormalize(r rune) bool {
	return slices.Contains(spacesToNormalize, r)
}

func isZeroWidth(r rune) bool {
	return slices.Contains(zeroWidthChars, r)
}

func isControl(r rune) bool {
	return r >= controlMin && r <= controlMax && r != '\n' && r != '\t'
}
