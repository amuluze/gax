package term

import (
	"errors"
	"regexp"
	"strings"
)

// BufferPosition identifies a cell in the retained buffer. Line is the
// 0-based index into the combined scrollback + screen buffer; Col is the
// cell column.
type BufferPosition struct {
	Line int
	Col  int
}

// SearchRange limits search matches to a selection.
type SearchRange struct {
	Begin BufferPosition
	End   BufferPosition
}

// SearchOptions says how a search reads its query. The zero value is a
// case-insensitive literal search over the whole retained buffer.
type SearchOptions struct {
	MatchCase bool
	WholeWord bool
	Regexp    bool
	Range     *SearchRange
}

// SearchMatch is one match. End is exclusive and lies on the same line.
type SearchMatch struct {
	Start BufferPosition
	End   BufferPosition
}

// ValidateSearch reports whether query can be searched with options.
func ValidateSearch(query string, options SearchOptions) error {
	if query == "" {
		return errors.New("term: empty search query")
	}
	if options.Regexp {
		if _, err := regexp.Compile(query); err != nil {
			return err
		}
	}
	return nil
}

// Search appends literal matches for query to dst, up to limit matches
// (limit <= 0 means unlimited).
func (t *Terminal) Search(dst []SearchMatch, query string, limit int) ([]SearchMatch, bool) {
	return t.SearchWith(dst, query, SearchOptions{}, limit)
}

// SearchWith appends matches for query with options to dst.
func (t *Terminal) SearchWith(dst []SearchMatch, query string, options SearchOptions, limit int) ([]SearchMatch, bool) {
	if query == "" {
		return dst, false
	}
	var re *regexp.Regexp
	if options.Regexp {
		var err error
		re, err = regexp.Compile(query)
		if err != nil {
			return dst, false
		}
	}
	truncated := false
	lines := len(t.hist) + len(t.screen)
	for line := 0; line < lines; line++ {
		if limit > 0 && len(dst) >= limit {
			truncated = true
			break
		}
		text, cells := t.lineCells(line)
		if text == "" {
			continue
		}
		var spans [][2]int
		if options.Regexp {
			pattern := re
			if !options.MatchCase {
				pattern, _ = regexp.Compile("(?i)" + query)
			}
			for _, loc := range pattern.FindAllStringIndex(text, -1) {
				spans = append(spans, [2]int{loc[0], loc[1]})
			}
		} else {
			hay, needle := text, query
			if !options.MatchCase {
				hay = strings.ToLower(text)
				needle = strings.ToLower(query)
			}
			from := 0
			for {
				idx := strings.Index(hay[from:], needle)
				if idx < 0 {
					break
				}
				start := from + idx
				end := start + len(needle)
				spans = append(spans, [2]int{start, end})
				from = end
				if from > len(hay) {
					break
				}
			}
		}
		for _, span := range spans {
			if options.WholeWord && !wholeWord(text, span[0], span[1]) {
				continue
			}
			start := BufferPosition{Line: line, Col: byteToCell(cells, span[0])}
			end := BufferPosition{Line: line, Col: byteToCell(cells, span[1])}
			if options.Range != nil && !positionInRange(start, *options.Range) {
				continue
			}
			dst = append(dst, SearchMatch{Start: start, End: end})
			if limit > 0 && len(dst) >= limit {
				truncated = true
				break
			}
		}
	}
	return dst, truncated
}

func (t *Terminal) lineCells(line int) (string, []Cell) {
	if line < 0 {
		return "", nil
	}
	if line < len(t.hist) {
		cells := t.hist[line].Cells
		return cellsString(cells), cells
	}
	idx := line - len(t.hist)
	if idx < 0 || idx >= len(t.screen) {
		return "", nil
	}
	cells := t.screen[idx].Cells
	return cellsString(cells), cells
}

func cellsString(cells []Cell) string {
	var b strings.Builder
	for _, c := range cells {
		if c.Attr&WideTail != 0 {
			continue
		}
		if c.R == 0 {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(c.R)
	}
	return strings.TrimRight(b.String(), " ")
}

func byteToCell(cells []Cell, offset int) int {
	seen := 0
	for i, c := range cells {
		if seen >= offset {
			return i
		}
		if c.Attr&WideTail != 0 {
			continue
		}
		if c.R == 0 {
			seen++
		} else {
			seen += len(string(c.R))
		}
	}
	return len(cells)
}

func wholeWord(text string, start, end int) bool {
	isWord := func(b byte) bool {
		return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
	}
	if start > 0 && isWord(text[start-1]) {
		return false
	}
	if end < len(text) && isWord(text[end]) {
		return false
	}
	return true
}

func positionInRange(pos BufferPosition, r SearchRange) bool {
	if pos.Line < r.Begin.Line || pos.Line > r.End.Line {
		return false
	}
	if pos.Line == r.Begin.Line && pos.Col < r.Begin.Col {
		return false
	}
	if pos.Line == r.End.Line && pos.Col > r.End.Col {
		return false
	}
	return true
}
