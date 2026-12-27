package wire

import (
	"strings"
	"unicode"
)

// The two cleanings of a peer's text. Library names, local titles, music,
// genres, chapters and lyrics are OMLP's (base 2.1: CleanName), which
// keeps the joiners some scripts need and the flags made of tag
// characters. The names of servers and groups are MSFP's (core 9.1:
// CleanText), which keeps no invisible character: two servers' names must
// not differ by what nobody sees.

// CleanText cleans the name of a server or a group, or another text of
// MSFP's own, as MSFP core section 9.1 says, cut to max code points: each
// run of white space one space, other control and format characters
// removed, both ends trimmed, cut, and trimmed again. Text, never markup:
// whoever shows it escapes it.
func CleanText(s string, max int) string {
	s = oneSpace(s)
	s = strings.Map(func(r rune) rune {
		if invisible(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max]))
	}
	return s
}

// The characters CleanName keeps among the format characters: the
// joiners, and those of a flag made of tag characters.
const (
	nameZWNJ     = '\u200c'
	nameZWJ      = '\u200d'
	nameFlag     = '\U0001f3f4' // the black flag such a flag starts with
	nameTagFirst = '\U000e0020'
	nameTagLast  = '\U000e007e'
	nameTagEnd   = '\U000e007f'

	nameEnds = " \u200c\u200d" // what is trimmed of both ends
)

// CleanName cleans a name or a line of text of OMLP's as its base section
// 2.1 says, cut to max code points: each run of white space one space;
// other control and format characters removed, but the joiners (U+200C,
// U+200D) and the tag characters of a complete flag; spaces and joiners
// trimmed of both ends; cut, before a flag the cut would fall in, and
// trimmed again. Text, never markup: whoever shows it escapes it.
func CleanName(s string, max int) string {
	in := []rune(oneSpace(s))
	out := make([]rune, 0, len(in))
	for i := 0; i < len(in); {
		if n := flagLen(in[i:]); n > 0 {
			out = append(out, in[i:i+n]...)
			i += n
			continue
		}
		if r := in[i]; r == nameZWNJ || r == nameZWJ || !invisible(r) {
			out = append(out, r)
		}
		i++
	}
	t := []rune(strings.Trim(string(out), nameEnds))
	if len(t) <= max {
		return string(t)
	}
	cut := 0
	for cut < max {
		n := flagLen(t[cut:])
		if n > 0 && cut+n > max {
			break
		}
		if n == 0 {
			n = 1
		}
		cut += n
	}
	return strings.Trim(string(t[:cut]), nameEnds)
}

// flagLen is how many code points the complete flag r starts with has: a
// black flag, one or more tag characters, and the closing tag; 0 for none.
func flagLen(r []rune) int {
	if len(r) == 0 || r[0] != nameFlag {
		return 0
	}
	n := 1
	for n < len(r) && r[n] >= nameTagFirst && r[n] <= nameTagLast {
		n++
	}
	if n == 1 || n == len(r) || r[n] != nameTagEnd {
		return 0
	}
	return n + 1
}

// oneSpace makes each run of white space one space, those of both ends
// none.
func oneSpace(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.Is(unicode.White_Space, r) }), " ")
}

// invisible says whether r is a control or a format character.
func invisible(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }
