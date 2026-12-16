package engine

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

func webRunes(s string, points bool) []rune {
	if points && utf8.ValidString(s) {
		return []rune(s)
	}
	u := jsstring.Encode(s)
	out := make([]rune, 0, len(u))
	for i := 0; i < len(u); i++ {
		r := rune(u[i])
		if points && i+1 < len(u) && utf16.IsSurrogate(r) {
			if p := utf16.DecodeRune(r, rune(u[i+1])); p != utf8.RuneError {
				r = p
				i++
			}
		}
		out = append(out, r)
	}
	return out
}
func webFromRunes(rs []rune) string {
	var b strings.Builder
	for _, r := range rs {
		if utf16.IsSurrogate(r) {
			b.WriteString(jsstring.Decode([]uint16{uint16(r)}))
		} else {
			b.WriteRune(r)
		}
	}
	return jsstring.Normalize(b.String())
}
func (m *machine) webNumeric(v value) float64 {
	if v.K == "bigint" {
		m.fail("TypeError", "Cannot convert a BigInt value to a number.")
	}
	if v.K == "object" || v.K == "symbol" || v.K == "array" {
		return m.numericFloat(v)
	}
	return v.number()
}
func (m *machine) webInt(v value, def int) int {
	if v.K == "" {
		return def
	}
	x := m.webNumeric(v)
	if math.IsNaN(x) {
		return 0
	}
	return int(min(max(x, -1<<52), 1<<52))
}

// Validate arguments only as each method consumes them. In particular a
// throwing conversion of the first index takes precedence over a bad end.
func (m *machine) webArg(k string, n int, v value) value {
	if m.opaque(v) {
		m.fail("TypeError", fmt.Sprintf("String.%s expects argument %d to be a data value.", k, n))
	}
	return v
}
func (m *machine) webReceiverText(k string, v value) string {
	if v.nullish() {
		m.fail("TypeError", "String.prototype."+k+" called on null or undefined.")
	}
	return m.stringify(v)
}

func (m *machine) webStr(k string, self value, args []value) value {
	a, b := arg(args, 0), arg(args, 1)
	s := self.S
	if self.K != "string" && k != "fromCharCode" && k != "fromCodePoint" {
		s = m.webReceiverText(k, self)
		self = str(s)
	}
	switch k {
	case "at", "charAt", "charCodeAt", "codePointAt", "normalize", "repeat", "padStart", "padEnd", "split", "indexOf", "lastIndexOf", "includes", "startsWith", "endsWith", "slice", "substring", "substr":
		m.webArg(k, 1, a)
	}
	m.charge(6 * len(s))
	switch k {
	case "fromCharCode", "fromCodePoint":
		out := make([]rune, len(args))
		m.charge(8 * len(args))
		for i, v := range args {
			n := v.number()
			if k == "fromCodePoint" || v.K == "symbol" || v.K == "bigint" {
				n = m.webNumeric(v)
			}
			if k == "fromCharCode" {
				out[i] = rune(uint16(n))
			} else {
				if n < 0 || n > utf8.MaxRune || n != math.Trunc(n) {
					m.fail("RangeError", "Arguments contain a value that is out of range of code points")
				}
				out[i] = rune(n)
			}
		}
		return str(webFromRunes(out))
	case "concat":
		var out strings.Builder
		out.WriteString(s)
		for i, v := range args {
			x := m.stringify(m.webArg(k, i+1, v))
			m.charge(len(x))
			out.WriteString(x)
		}
		return str(jsstring.Normalize(out.String()))
	case "isWellFormed":
		return boolean(utf8.ValidString(s))
	case "toWellFormed":
		return str(jsstring.WellFormed(s))
	case "trim", "trimEnd", "trimStart":
		space := func(r rune) bool { return r == '\ufeff' || unicode.IsSpace(r) && r != 0x85 }
		if k != "trimStart" {
			s = strings.TrimRightFunc(s, space)
		}
		if k != "trimEnd" {
			s = strings.TrimLeftFunc(s, space)
		}
		return str(s)
	case "toUpperCase", "toLowerCase", "toLocaleUpperCase", "toLocaleLowerCase":
		upper := strings.Contains(k, "Upper")
		if upper {
			s = strings.ReplaceAll(s, "ß", "SS")
		}
		r := webRunes(s, true)
		for i, c := range r {
			if upper {
				r[i] = unicode.ToUpper(c)
			} else {
				r[i] = unicode.ToLower(c)
			}
		}
		return str(webFromRunes(r))
	case "normalize":
		form := "NFC"
		if a.K != "" {
			form = m.stringify(a)
		}
		if !webIn(form, "NFC NFD NFKC NFKD") {
			m.fail("RangeError", fmt.Sprintf(`String.normalize expects the form "NFC", "NFD", "NFKC", or "NFKD" (got %q).`, form))
		}
		return str(webNormalize(s, form))
	case "Symbol.iterator":
		var out []value
		for _, c := range webRunes(s, true) {
			m.charge(64)
			out = append(out, str(webFromRunes([]rune{c})))
		}
		return m.array(out)
	case "repeat":
		n := m.webNumeric(a)
		count := int(math.Trunc(n))
		if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			m.fail("RangeError", "String.repeat expects a finite non-negative count.")
		}
		if s == "" {
			return str("")
		}
		if n > float64((1<<25)/len(s)) {
			m.fail("RangeError", "Invalid string length")
		}
		m.charge(count * len(s))
		return str(jsstring.Normalize(strings.Repeat(s, count)))
	}
	u := jsstring.Encode(s)
	n := len(u)
	relative := func(v value, d int) int {
		i := m.webInt(v, d)
		if i < 0 {
			i += n
		}
		return min(n, max(0, i))
	}
	switch k {
	case "padStart", "padEnd":
		size := m.webInt(a, 0)
		if size <= n {
			return self
		}
		if size >= 1<<25 {
			m.fail("RangeError", "Invalid string length")
		}
		m.webArg(k, 2, b)
		pad := []uint16{' '}
		if b.K != "" {
			pad = jsstring.Encode(m.stringify(b))
		}
		if len(pad) == 0 {
			return self
		}
		m.charge(size * 6)
		out := make([]uint16, size)
		start := 0
		if k == "padStart" {
			start = size - n
		}
		copy(out[start:], u)
		for i := 0; i < size-n; i++ {
			j := i
			if k == "padEnd" {
				j += n
			}
			out[j] = pad[i%len(pad)]
		}
		return str(jsstring.Decode(out))
	case "slice", "substring", "substr":
		i, j := 0, 0
		if k == "substring" {
			i = min(n, max(0, m.webInt(a, 0)))
		} else {
			i = relative(a, 0)
		}
		m.webArg(k, 2, b)
		if k == "slice" {
			j = relative(b, n)
		}
		if k == "substring" {
			j = min(n, max(0, m.webInt(b, n)))
			if j < i {
				i, j = j, i
			}
		}
		if k == "substr" {
			j = min(n, i+max(0, m.webInt(b, n)))
		}
		return str(jsstring.Decode(u[i:max(i, j)]))
	case "at", "charAt", "charCodeAt", "codePointAt":
		i := m.webInt(a, 0)
		if k == "at" && i < 0 {
			i += n
		}
		if i < 0 || i >= n {
			if k == "charAt" {
				return str("")
			}
			if k == "charCodeAt" {
				return num(math.NaN())
			}
			return value{}
		}
		if k == "at" || k == "charAt" {
			return str(jsstring.Decode(u[i : i+1]))
		}
		r := rune(u[i])
		if k == "codePointAt" && i+1 < n {
			if p := utf16.DecodeRune(r, rune(u[i+1])); p != utf8.RuneError {
				r = p
			}
		}
		return num(float64(r))
	case "split":
		limit := int(uint32(m.webInt(m.webArg(k, 2, b), -1)))
		if limit == 0 {
			return m.array(nil)
		}
		if a.K == "" {
			return m.array([]value{self})
		}
		if m.webClass(a) == "RegExp" {
			return m.webSplitRE(s, m.Heap[a.R].Web, limit)
		}
		delim := jsstring.Encode(m.stringify(a))
		var out []value
		start := 0
		for i := 0; i+len(delim) <= n && len(out) < limit; {
			if len(delim) == 0 {
				if i == n {
					break
				}
				out = append(out, str(jsstring.Decode(u[i:i+1])))
				i++
			} else if slices.Equal(u[i:i+len(delim)], delim) {
				out = append(out, str(jsstring.Decode(u[start:i])))
				i += len(delim)
				start = i
			} else {
				i++
				continue
			}
			m.charge(64)
		}
		if len(delim) > 0 && len(out) < limit {
			out = append(out, str(jsstring.Decode(u[start:])))
		}
		return m.array(out)
	case "indexOf", "lastIndexOf", "startsWith", "endsWith", "includes":
		if m.webClass(a) == "RegExp" && k != "indexOf" && k != "lastIndexOf" {
			m.fail("TypeError", "String."+k+" does not accept a regular expression.")
		}
		needle := jsstring.Encode(m.stringify(a))
		i := max(0, min(n, m.webInt(m.webArg(k, 2, b), 0)))
		if k == "startsWith" {
			return boolean(slices.Equal(u[i:min(i+len(needle), n)], needle))
		}
		if k == "endsWith" {
			if b.K == "" {
				i = n
			}
			return boolean(slices.Equal(u[max(0, i-len(needle)):i], needle))
		}
		step := 1
		if k == "lastIndexOf" {
			if math.IsNaN(b.number()) {
				i = n
			}
			i = min(i, n-len(needle))
			step = -1
		}
		for ; i >= 0 && i+len(needle) <= n; i += step {
			if slices.Equal(u[i:i+len(needle)], needle) {
				if k == "includes" {
					return boolean(true)
				}
				return num(float64(i))
			}
		}
		if k == "includes" {
			return boolean(false)
		}
		return num(-1)
	}
	return value{}
}

const webHex = "0123456789ABCDEF"

func webPercent(s, allowed string, plus bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(allowed, c) >= 0 {
			b.WriteByte(c)
		} else if c == ' ' && plus {
			b.WriteByte('+')
		} else {
			b.WriteByte('%')
			b.WriteByte(webHex[c>>4])
			b.WriteByte(webHex[c&15])
		}
	}
	return b.String()
}

func (m *machine) webURI(name, s string) string {
	m.charge(4 * len(s))
	reserved := ";/?:@&=+$,#"
	if strings.HasSuffix(name, "Component") {
		reserved = ""
	}
	if strings.HasPrefix(name, "encode") {
		if !utf8.ValidString(s) {
			m.fail("URIError", name+" received malformed URI data: String contained an illegal UTF-16 sequence.")
		}
		return webPercent(s, "-_.!~*'()"+reserved, false)
	}
	bad := func() { m.fail("URIError", name+" received malformed URI data: URI error") }
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		var chunk [4]byte
		for j := 0; j < 4; j++ {
			if i+3 > len(s) || s[i] != '%' {
				bad()
			}
			n, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err != nil {
				bad()
			}
			chunk[j] = byte(n)
			i += 3
			if utf8.FullRune(chunk[:j+1]) {
				if !utf8.Valid(chunk[:j+1]) {
					bad()
				}
				if j == 0 && strings.IndexByte(reserved, byte(n)) >= 0 {
					b.WriteString(s[i-3 : i])
				} else {
					b.Write(chunk[:j+1])
				}
				break
			}
		}
	}
	return b.String()
}

// UTF-8 lexical order only differs from UTF-16 for supplementary
// characters relative to surrogates and high BMP characters. Cache keys
// for dense string arrays on that path; defer all other sorts to arrays.
func (m *machine) webStringSort(a value) bool {
	if a.K != "array" {
		return false
	}
	o := m.Heap[a.R]
	if o.SparseLength != 0 || o.Sealed || o.NonExtensible {
		return false
	}
	supplementary := false
	for _, v := range o.Items {
		if v.K != "string" {
			return false
		}
		if !supplementary {
			for _, r := range v.S {
				if r > 0xffff {
					supplementary = true
					break
				}
			}
		}
	}
	if !supplementary {
		return false
	}
	m.checkArrayMutation(o, len(o.Items), false)
	keys := make(map[string][]uint16)
	for _, v := range o.Items {
		if _, ok := keys[v.S]; !ok {
			m.charge(64 + 2*len(v.S))
			keys[v.S] = jsstring.Encode(v.S)
		}
	}
	slices.SortStableFunc(o.Items, func(x, y value) int { return slices.Compare(keys[x.S], keys[y.S]) })
	return true
}

func (m *machine) webRaw(args []value) value {
	template := arg(args, 0)
	var raw value
	if !template.nullish() && !m.opaque(template) {
		raw = m.boundaryRead(template, "raw")
	}
	if raw.nullish() || m.opaque(raw) {
		m.fail("TypeError", "String.raw expects a template object with a raw array.")
	}
	var units []uint16
	var n int
	if raw.K == "string" {
		units = jsstring.Encode(raw.S)
		n = len(units)
	} else {
		n = m.webInt(m.boundaryRead(raw, "length"), 0)
	}
	if n > 1<<25 {
		m.fail("RangeError", "Invalid string length")
	}
	var out strings.Builder
	appendPart := func(v value) {
		s := m.stringify(v)
		m.charge(len(s) + 1)
		out.WriteString(s)
	}
	for i := 0; i < n; i++ {
		if i > 0 && i < len(args) {
			appendPart(args[i])
		}
		if units != nil {
			appendPart(str(jsstring.Decode(units[i : i+1])))
		} else {
			appendPart(m.boundaryRead(raw, strconv.Itoa(i)))
		}
	}
	return str(jsstring.Normalize(out.String()))
}
