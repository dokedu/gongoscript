package engine

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf16"
)

func (m *machine) primitiveMethod(v value, k string) (value, bool) {
	switch v.K {
	case "string":
		switch k {
		case "substring", "substr", "padStart", "padEnd", "at", "replace", "replaceAll", "indexOf", "lastIndexOf", "charAt", "charCodeAt", "codePointAt", "trimStart", "trimEnd", "toString", "valueOf", "toWellFormed", "isWellFormed", "localeCompare":
			return native("str." + k), true
		}
	case "native":
		if v.S == "String" && (k == "fromCharCode" || k == "fromCodePoint") {
			return native("str." + k), true
		}
	}
	return value{}, false
}
func (m *machine) strMethod(k string, v value, args []value) value {
	a, b := arg(args, 0), arg(args, 1)
	s := v.S
	switch k {
	case "fromCharCode", "fromCodePoint":
		var buf strings.Builder
		for _, arg := range args {
			r := rune(arg.number())
			if k == "fromCharCode" {
				r = rune(uint16(r))
			} else if r < 0 || r > 0x10ffff || float64(r) != arg.number() {
				m.fail("RangeError", "Invalid code point")
			}
			buf.WriteRune(r)
		}
		return str(buf.String())
	case "trimStart":
		return str(strings.TrimLeftFunc(s, unicode.IsSpace))
	case "trimEnd":
		return str(strings.TrimRightFunc(s, unicode.IsSpace))
	case "indexOf":
		return num(float64(strings.Index(s, a.text())))
	case "lastIndexOf":
		return num(float64(strings.LastIndex(s, a.text())))
	case "toWellFormed", "valueOf", "toString":
		return v
	case "isWellFormed":
		return boolean(true)
	case "localeCompare":
		return num(float64(strings.Compare(s, a.text())))
	case "replace", "replaceAll":
		n := 1
		if k == "replaceAll" {
			n = -1
		}
		old, next := a.text(), b.text()
		count := strings.Count(s, old)
		if n == 1 {
			count = min(n, count)
		}
		m.charge(len(s) + len(next)*count)
		return str(strings.Replace(s, old, next, n))
	case "padStart", "padEnd":
		size := int(a.number())
		pad := " "
		if b.K != "" {
			pad = b.text()
		}
		count := size - len(s)
		if count <= 0 || pad == "" {
			return v
		}
		if size >= 1<<25 {
			m.fail("RangeError", "Invalid string length")
		}
		m.charge(size)
		pad = strings.Repeat(pad, (count+len(pad)-1)/len(pad))[:count]
		if k == "padStart" {
			return str(pad + s)
		}
		return str(s + pad)
	}
	m.charge(8 * len(s))
	u := utf16.Encode([]rune(s))
	i := int(a.number())
	if a.K == "" || math.IsNaN(a.number()) {
		i = 0
	}
	switch k {
	case "substring", "substr":
		end := len(u)
		if b.K != "" {
			end = int(b.number())
		}
		if k == "substr" {
			if i < 0 {
				i = max(0, len(u)+i)
			}
			end = i + max(0, end)
		}
		i = max(0, min(i, len(u)))
		end = max(0, min(end, len(u)))
		if end < i {
			i, end = end, i
		}
		return str(string(utf16.Decode(u[i:end])))
	case "at":
		if i < 0 {
			i += len(u)
		}
	}
	if i < 0 || i >= len(u) {
		if k == "charAt" {
			return str("")
		}
		if k == "charCodeAt" {
			return num(math.NaN())
		}
		return value{}
	}
	if k == "charCodeAt" {
		return num(float64(u[i]))
	}
	if k == "codePointAt" {
		return num(float64(utf16.Decode(u[i:min(i+2, len(u))])[0]))
	}
	return str(string(rune(u[i])))
}
