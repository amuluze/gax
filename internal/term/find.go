package term

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Pure standard-library replacement for the upstream text/find query used by
// search.go: literal case-sensitive/insensitive matching, optional whole-word
// bounds and Go regular expressions, reporting non-overlapping byte ranges.

const defaultSearchLimit = 10_000

type findOptions struct {
	CaseSensitive bool
	WholeWord     bool
	Regexp        bool
}

type findMatch struct {
	Start, End int
}

type findQuery struct {
	pattern string
	options findOptions
	re      *regexp.Regexp
}

func compileFindQuery(pattern string, options findOptions) (*findQuery, error) {
	q := &findQuery{pattern: pattern, options: options}
	if pattern == "" {
		return q, nil
	}
	if !options.Regexp && options.CaseSensitive {
		return q, nil
	}
	expression := pattern
	if !options.Regexp {
		expression = regexp.QuoteMeta(pattern)
	}
	flags := "(?m"
	if !options.CaseSensitive {
		flags += "i"
	}
	re, err := regexp.Compile(flags + ")" + expression)
	if err != nil {
		return nil, err
	}
	q.re = re
	return q, nil
}

func (q *findQuery) Empty() bool { return q == nil || q.pattern == "" }

func (q *findQuery) Matches(dst []findMatch, value string, limit int) ([]findMatch, bool) {
	if q.Empty() {
		return dst, false
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	if q.options.Regexp {
		for _, span := range q.re.FindAllStringIndex(value, -1) {
			if q.options.WholeWord && !findWholeWord(value, span[0], span[1]) {
				continue
			}
			if len(dst) >= limit {
				return dst, true
			}
			dst = append(dst, findMatch{Start: span[0], End: span[1]})
		}
		return dst, false
	}
	for from := 0; from <= len(value); {
		start, end, ok := q.literalAt(value, from)
		if !ok {
			break
		}
		if q.options.WholeWord && !findWholeWord(value, start, end) {
			from = start + runeByteLen(value, start)
			continue
		}
		if len(dst) >= limit {
			return dst, true
		}
		dst = append(dst, findMatch{Start: start, End: end})
		from = end
	}
	return dst, false
}

func (q *findQuery) literalAt(value string, from int) (int, int, bool) {
	if q.re == nil {
		idx := strings.Index(value[from:], q.pattern)
		if idx < 0 {
			return 0, 0, false
		}
		return from + idx, from + idx + len(q.pattern), true
	}
	found := q.re.FindStringIndex(value[from:])
	if found == nil {
		return 0, 0, false
	}
	return from + found[0], from + found[1], true
}

func runeByteLen(value string, at int) int {
	if at >= len(value) {
		return 1
	}
	_, size := utf8.DecodeRuneInString(value[at:])
	return size
}

func findWholeWord(value string, start, end int) bool {
	if start == end {
		return true
	}
	first, _ := utf8.DecodeRuneInString(value[start:end])
	last, _ := utf8.DecodeLastRuneInString(value[start:end])
	if start > 0 && isFindWordRune(first) {
		if prev, _ := utf8.DecodeLastRuneInString(value[:start]); isFindWordRune(prev) {
			return false
		}
	}
	if end < len(value) && isFindWordRune(last) {
		if next, _ := utf8.DecodeRuneInString(value[end:]); isFindWordRune(next) {
			return false
		}
	}
	return true
}

func isFindWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
