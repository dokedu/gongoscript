package engine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

const webREFlags = "dgimsuvy"

var webFlagKeys = map[string]string{"hasIndices": "d", "global": "g", "ignoreCase": "i", "multiline": "m", "dotAll": "s", "unicode": "u", "unicodeSets": "v", "sticky": "y"}

func webSource(pattern string) string {
	if pattern == "" {
		return "(?:)"
	}
	var b strings.Builder
	inClass, escaped := false, false
	for _, c := range webRunes(pattern, true) {
		if !escaped {
			switch c {
			case '[':
				inClass = true
			case ']':
				inClass = false
			case '/':
				if !inClass {
					b.WriteByte('\\')
				}
			}
		}
		switch c {
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case 0x2028, 0x2029:
			fmt.Fprintf(&b, `\u%04x`, c)
		default:
			if utf16.IsSurrogate(c) {
				b.WriteString(jsstring.Decode([]uint16{uint16(c)}))
			} else {
				b.WriteRune(c)
			}
		}
		escaped = c == '\\' && !escaped
	}
	return b.String()
}
func webEscape(s string) string {
	var b strings.Builder
	for i, c := range webRunes(s, true) {
		switch {
		case i == 0 && webWord(c) && c != '_' || strings.ContainsRune(", -=<>#&!%:;@~'`\"", c):
			fmt.Fprintf(&b, `\x%02x`, c)
		case strings.ContainsRune(`^$\.*+?()[]{}|/`, c):
			b.WriteByte('\\')
			b.WriteRune(c)
		case strings.ContainsRune("\n\r\t\f\v", c):
			b.WriteString(strings.Trim(strconv.QuoteRune(c), "'"))
		case utf16.IsSurrogate(c) || unicode.IsSpace(c):
			fmt.Fprintf(&b, `\u%04x`, c)
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}
func webRegProp(w *webData, k string) value {
	switch k {
	case "source":
		return str(webSource(w.Pattern))
	case "flags":
		return str(w.Flags)
	case "lastIndex":
		return num(w.LastIndex)
	}
	return boolean(strings.Contains(w.Flags, webFlagKeys[k]))
}
func (m *machine) webRegExp(a, b value, construct bool, caller string) value {
	var pattern, flags string
	if m.webClass(a) == "RegExp" {
		if !construct && b.K == "" && m.boundaryRead(a, "constructor") == m.Heap[1].Props["RegExp"] {
			return a
		}
		w := m.Heap[a.R].Web
		pattern = w.Pattern
		flags = w.Flags
	} else if a.K != "" {
		if a == m.Heap[1].Props["__webProtoRegExp"] {
			pattern = "[object Object]"
		} else {
			pattern = m.stringify(a)
		}
	}
	if b.K != "" {
		if b.K != "string" {
			m.fail("SyntaxError", `RegExp flags must be a string of flag characters (e.g. "g", "gi"), not `+b.K+".")
		}
		flags = ""
		for _, c := range webREFlags {
			if strings.ContainsRune(b.S, c) {
				flags += string(c)
			}
		}
		if len(flags) != len(b.S) || strings.Contains(flags, "uv") {
			m.fail("SyntaxError", fmt.Sprintf(`new RegExp(...) received invalid flags %q (Invalid flags supplied to RegExp constructor.). Valid flags are d, g, i, m, s, u, v, and y.`, b.S))
		}
	}
	m.charge(128 * len(pattern))
	if _, msg := webCompile(pattern, flags); msg != "" {
		m.fail("SyntaxError", fmt.Sprintf(`%s received the string %q, which is not a valid regular expression pattern (%s). To match a literal string, use RegExp.escape().`, caller, pattern, msg))
	}
	v := m.webNew("RegExp")
	m.Heap[v.R].Web = &webData{Pattern: pattern, Flags: flags}
	return v
}
func (m *machine) webExec(k string, self, a value) value {
	if k == "toString" && self == m.Heap[1].Props["__webProtoRegExp"] {
		return str("/(?:)/")
	}
	if m.webClass(self) != "RegExp" {
		m.webReceiver("RegExp", k, self)
	}
	if k == "toString" {
		return str(m.stringify(self))
	}
	w := m.Heap[self.R].Web
	x := m.webMatcher(w, m.stringify(a))
	p := 0
	cursor := strings.ContainsAny(w.Flags, "gy")
	if cursor {
		p = x.cursor(w.LastIndex)
	}
	cs := x.find(p, strings.Contains(w.Flags, "y"))
	if cursor {
		w.LastIndex = 0
		if cs != nil {
			w.LastIndex = float64(x.offsets[cs[0].end])
		}
	}
	if k == "test" {
		return boolean(cs != nil)
	}
	return x.result(cs)
}
func (m *machine) webMatches(args []value) value {
	p, k := arg(args, 1), arg(args, 2).S
	s := m.webReceiverText(k, arg(args, 0))
	var w *webData
	if m.webClass(p) == "RegExp" {
		w = m.Heap[p.R].Web
		if (k == "matchAll" || k == "replaceAll") && !strings.Contains(w.Flags, "g") {
			m.fail("TypeError", "String."+k+" requires a global regular expression.")
		}
	} else if k == "replace" || k == "replaceAll" {
		w = &webData{Pattern: regexp.QuoteMeta(m.stringify(p))}
		if k == "replaceAll" {
			w.Flags = "g"
		}
	} else {
		flags := value{}
		if k == "matchAll" {
			flags = str("g")
		}
		r := m.webRegExp(p, flags, true, "String."+k)
		w = m.Heap[r.R].Web
	}
	x := m.webMatcher(w, s)
	sticky := strings.Contains(w.Flags, "y")
	if k == "search" {
		cs := x.find(0, sticky)
		if cs == nil {
			return num(-1)
		}
		return num(float64(x.offsets[cs[0].start]))
	}
	global := strings.Contains(w.Flags, "g")
	start := 0
	if k == "matchAll" || sticky && !global {
		start = x.cursor(w.LastIndex)
	}
	if global && k != "matchAll" {
		w.LastIndex = 0
	}
	var out []value
	for start <= len(x.text) {
		cs := x.find(start, sticky)
		if !global && sticky {
			w.LastIndex = 0
			if cs != nil {
				w.LastIndex = float64(x.offsets[cs[0].end])
			}
		}
		if cs == nil {
			break
		}
		if k == "match" {
			if !global {
				return x.result(cs)
			}
			out = append(out, x.part(cs[0]))
		} else {
			out = append(out, x.result(cs))
		}
		m.charge(64)
		if !global {
			break
		}
		start = cs[0].end
		if start == cs[0].start {
			start++
		}
	}
	if k == "match" && len(out) == 0 {
		return value{K: "null"}
	}
	if k == "matchAll" {
		it := m.newCollectionIterator(m.array(out), "values")
		m.Heap[it.R].hidden("Symbol.toStringTag", str("Array Iterator"))
		return it
	}
	return m.array(out)
}

func (m *machine) webSplitRE(s string, w *webData, limit int) value {
	x := m.webMatcher(w, s)
	var out []value
	prev := 0
	for start := 0; start <= len(x.text); {
		cs := x.find(start, false)
		if cs == nil {
			break
		}
		a, b := cs[0].start, cs[0].end
		if len(x.text) == 0 {
			return m.array(nil)
		}
		if a == b && (a == prev || a == len(x.text)) {
			start = a + 1
			continue
		}
		out = append(out, x.part(webSpan{prev, a}))
		m.charge(64)
		if len(out) == limit {
			return m.array(out)
		}
		for _, c := range cs[1:] {
			out = append(out, x.part(c))
			m.charge(64)
			if len(out) == limit {
				return m.array(out)
			}
		}
		prev = b
		start = b
		if a == b {
			start++
		}
	}
	out = append(out, x.part(webSpan{prev, len(x.text)}))
	return m.array(out)
}
func (m *machine) webSub(match, replacement value) string {
	if match.K != "array" {
		m.fail("TypeError", "Expected a match array")
	}
	o := m.Heap[match.R]
	groups := o.Props["groups"]
	s := m.stringify(replacement)
	if !strings.Contains(s, "$") {
		return s
	}
	m.charge(len(s))
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		var sub string
		switch c := s[i+1]; c {
		case '$':
			sub = "$"
		case '&':
			sub = arg(o.Items, 0).S
		case '`', '\'':
			input := o.Props["input"]
			pos := o.Props["index"]
			bounds := []value{num(0), pos}
			if c == '\'' {
				bounds = []value{num(pos.N + float64(len(jsstring.Encode(arg(o.Items, 0).S))))}
			}
			sub = m.webStr("slice", input, bounds).S
		case '<':
			j := strings.IndexByte(s[i+2:], '>')
			if groups.K == "" || j < 0 {
				b.WriteByte('$')
				continue
			}
			sub = m.get(groups, s[i+2:i+2+j]).S
			i += j + 1
		default:
			if c < '0' || c > '9' {
				b.WriteByte('$')
				continue
			}
			n := int(c - '0')
			if i+2 < len(s) && s[i+2] >= '0' && s[i+2] <= '9' {
				j := n*10 + int(s[i+2]-'0')
				if j > 0 && j < len(o.Items) {
					n = j
					i++
				}
			}
			if n == 0 || n >= len(o.Items) {
				b.WriteByte('$')
				continue
			}
			sub = o.Items[n].S
		}
		i++
		m.charge(len(sub))
		b.WriteString(sub)
	}
	return jsstring.Normalize(b.String())
}

// Join untouched spans and replacements in one pass over the original
// code units. A match can begin or end inside a surrogate pair.
func (m *machine) webReplace(input, matches, replacements value) value {
	if matches.K != "array" || replacements.K != "array" {
		m.fail("TypeError", "Invalid replacement list.")
	}
	s := m.webReceiverText("replace", input)
	m.charge(6 * len(s))
	units := jsstring.Encode(s)
	out := make([]uint16, 0, len(units))
	pos := 0
	for i, match := range m.Heap[matches.R].Items {
		o := m.Heap[match.R]
		start := int(o.Props["index"].N)
		end := start + len(jsstring.Encode(arg(o.Items, 0).S))
		if start < pos || start > len(units) || end > len(units) {
			m.fail("TypeError", "Invalid match range.")
		}
		replacement := arg(m.Heap[replacements.R].Items, i).S
		m.charge(6 * len(replacement))
		out = append(out, units[pos:start]...)
		out = append(out, jsstring.Encode(replacement)...)
		pos = end
	}
	return str(jsstring.Decode(append(out, units[pos:]...)))
}
