package tools

import (
	"fmt"

	"github.com/alvarosdev/lex-chile-mcp/internal/cgr"
)

// DocumentPart scopes the document text of a CGR getter: which part it is and
// its rune offsets [CharStart,CharEnd) in the whole document.
type DocumentPart struct {
	Part       int `json:"part"`
	TotalParts int `json:"total_parts"`
	CharStart  int `json:"char_start"`
	CharEnd    int `json:"char_end"`
}

// documentView is the requested part of one document.
type documentView struct {
	DocumentPart
	text  string
	total int // runes of the whole document
}

// checkPart applies the default (0 means the first part). The upper bound is
// known only after the document arrives, see viewPart.
func checkPart(part int) (int, error) {
	if part == 0 {
		return 1, nil
	}
	if part < 1 {
		return 0, fmt.Errorf("part must be 1 or greater, got %d", part)
	}
	return part, nil
}

// viewPart cuts the requested part of doc within the output budget. id names
// the document in the error.
func viewPart(id, doc string, part int) (documentView, error) {
	pages := cgr.PaginateStandard(doc)
	total := len([]rune(doc))
	if part > pages.Count() {
		return documentView{}, fmt.Errorf("part must be between 1 and %d for %q (%s chars), got %d",
			pages.Count(), id, humanCount(total), part)
	}
	page := pages.Range(part - 1)
	return documentView{
		DocumentPart: DocumentPart{
			Part: part, TotalParts: pages.Count(), CharStart: page.Start, CharEnd: page.End,
		},
		text:  pages.Slice(doc, part-1),
		total: total,
	}, nil
}

// signal renders the completeness signal every part carries: position, range,
// document total and how to continue. A part never poses as the whole.
func (v documentView) signal() string {
	s := fmt.Sprintf("**Documento:** part %d of %d · chars %d–%d of %d",
		v.Part, v.TotalParts, v.CharStart+1, v.CharEnd, v.total)
	if v.Part < v.TotalParts {
		s += fmt.Sprintf(" · continue with part=%d", v.Part+1)
	}
	return s
}

// section renders the text under a heading with its signal.
func (v documentView) section(heading, empty string) string {
	if v.text == "" {
		return fmt.Sprintf("\n*%s*\n\n%s\n", empty, v.signal())
	}
	return fmt.Sprintf("\n## %s\n\n%s\n\n%s\n", heading, v.text, v.signal())
}

// continuation renders the parts after the first: only the text and its
// signal, because part 1 carries the metadata and the citation.
func (v documentView) continuation(title, heading string) string {
	return fmt.Sprintf("# %s — part %d of %d\n\n## %s (continuación)\n\n%s\n%s",
		title, v.Part, v.TotalParts, heading, v.text, v.signal())
}
