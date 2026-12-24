package asides

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Where links in a plain-text message start and end. frontend/src/lib/messageLinks.ts
// mirrors this: what a message shares must match what the transcript draws.

var linkStart = regexp.MustCompile(`\]\(<|\]\(|<[A-Za-z][A-Za-z0-9+.-]*:|://|[Ww][Ww][Ww]\.`)

var maybeLiteral = regexp.MustCompile("[`<\\\\]|~~~|(?:^|\n)(?: {4}| {0,3}\t)")

// linkSpans finds everything that is part of a link: bare ones, links in angle
// brackets and Markdown targets.
func linkSpans(text string) [][2]int {
	var spans [][2]int
	for at := 0; ; {
		found := linkStart.FindStringIndex(text[at:])
		if found == nil {
			return spans
		}
		start, end := at+found[0], at+found[1]
		switch mark := text[start:end]; {
		case mark == "](":
			end = delimitedEnd(text, end, ')')
		case mark == "](<":
			end = delimitedEnd(text, end, '>')
		case mark[0] == '<':
			end = delimitedEnd(text, start, '>')
		default:
			end = max(bareEnd(text, start), start+1)
		}
		spans = append(spans, [2]int{start, end})
		at = end
	}
}

// isLabel reports whether the URL around index is a link's label, as in
// [https://…](…). Only a "[" right before it counts, and not after code, an
// escape or a tag, where it can be literal. When in doubt the URL stays whole:
// cutting a plain one short could share a name inside it.
func isLabel(text string, index int) bool {
	before := strings.TrimRight(text[:index], "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+.-")
	return strings.HasSuffix(before, "[") && !maybeLiteral.MatchString(before)
}

// bareEnd returns the end of a bare URL. Brackets it opened belong to it; a
// parenthesis it never closes does not.
func bareEnd(text string, start int) int {
	var opens []int
	brackets, end := 0, start
scan:
	for ; end < len(text) && strings.IndexByte("<>\"'`", text[end]) < 0 && !isSpace(text[end:]); end++ {
		switch text[end] {
		case '(':
			opens = append(opens, end)
		case ')':
			if len(opens) == 0 {
				return end
			}
			opens = opens[:len(opens)-1]
		case '[':
			brackets++
		case ']':
			if brackets > 0 {
				brackets--
			} else if strings.HasPrefix(text[end:], "](") && text[end-1] != '\\' && isLabel(text, start) {
				break scan
			}
		}
	}
	if len(opens) > 0 {
		return opens[0]
	}
	return end
}

// delimitedEnd returns the end of text in <…> or (…), which stops at a space or
// its closing character.
func delimitedEnd(text string, start int, closing byte) int {
	depth := 0
	for i := start; i < len(text); i++ {
		switch {
		case isSpace(text[i:]):
			return i
		case closing == ')' && text[i] == '(':
			depth++ // even escaped: the URL in it is drawn past its pair
		case text[i] == '\\' && i+1 < len(text) && text[i+1] == closing:
			i++ // an escaped one closes nothing
		case text[i] == closing:
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return len(text)
}

// isSpace reports whether text starts with what a browser's \s matches.
func isSpace(text string) bool {
	switch r, _ := utf8.DecodeRuneInString(text); {
	case r >= '\t' && r <= '\r', r >= 0x2000 && r <= 0x200a:
		return true
	default:
		return strings.ContainsRune(" \u00a0\u1680\u2028\u2029\u202f\u205f\u3000\ufeff", r)
	}
}
