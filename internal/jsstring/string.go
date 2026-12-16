// Package jsstring preserves JavaScript's UTF-16 code units using WTF-8 for
// isolated surrogates. Ordinary strings keep Go's usual UTF-8 representation.
package jsstring

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

func Encode(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for len(s) > 0 {
		if len(s) >= 3 && s[0] == 0xed && s[1]&0xe0 == 0xa0 && s[2]&0xc0 == 0x80 {
			out = append(out, 0xd000|uint16(s[1]&0x3f)<<6|uint16(s[2]&0x3f))
			s = s[3:]
			continue
		}
		r, n := utf8.DecodeRuneInString(s)
		s = s[n:]
		out = utf16.AppendRune(out, r)
	}
	return out
}
func Decode(units []uint16) string {
	var b strings.Builder
	for i := 0; i < len(units); i++ {
		r := rune(units[i])
		if !utf16.IsSurrogate(r) {
			b.WriteRune(r)
			continue
		}
		if i+1 < len(units) {
			if pair := utf16.DecodeRune(r, rune(units[i+1])); pair != utf8.RuneError {
				b.WriteRune(pair)
				i++
				continue
			}
		}
		b.WriteByte(0xed)
		b.WriteByte(0x80 | byte(r>>6)&63)
		b.WriteByte(0x80 | byte(r)&63)
	}
	return b.String()
}
func Normalize(s string) string {
	if !strings.Contains(s, "\xed") {
		return s
	}
	return Decode(Encode(s))
}
func WellFormed(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return string(utf16.Decode(Encode(s)))
}
