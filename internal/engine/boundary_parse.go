package engine

import (
	"math"
	"strconv"
	"strings"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

const boundaryDepth = 256
const jsonSyntaxPrefix = "JSON.parse received invalid JSON: JSON Parse error: "

type jsonField struct {
	holder int
	key    string
}
type jsonLiteral struct {
	value  value
	source string
}

// Parsing directly into the VM preserves insertion order, duplicate key semantics,
// negative zero, and the original token spelling used by reviver contexts.
type jsonParser struct {
	m        *machine
	reviver  value
	text     string
	pos      int
	literals map[jsonField]jsonLiteral
}

func (m *machine) parseJSON(input, reviver value) value {
	o := m.Heap[input.R]
	// The runtime treats plain records and arrays as already parsed.
	plain := o.Collection == nil && o.Web == nil && o.Typed == nil && !boundaryError(o) && o.Class != "Arguments" && o.Class != "Iterator"
	if input.K == "array" || input.K == "object" && plain {
		return input
	}
	text := m.stringify(input)
	if s, ok := m.typedString(input); ok {
		text = s
	}
	p := jsonParser{m: m, text: text, reviver: reviver}
	m.charge(len(text))
	if m.jsonCallback("JSON.parse", reviver) {
		p.literals = make(map[jsonField]jsonLiteral)
	}
	v := p.read(0, "", 0)
	p.space()
	if p.pos != len(text) {
		p.bad("Unable to parse JSON string")
	}
	if p.literals == nil {
		return v
	}
	holder := m.alloc("object")
	m.Heap[holder.R].put("", v)
	return p.revive(holder, "", 0)
}
func (p *jsonParser) bad(reason string) { p.m.fail("SyntaxError", jsonSyntaxPrefix+reason) }
func (p *jsonParser) peek() byte {
	if p.pos == len(p.text) {
		return 0
	}
	return p.text[p.pos]
}
func (p *jsonParser) eat(b byte) bool {
	if p.peek() != b {
		return false
	}
	p.pos++
	return true
}
func (p *jsonParser) space() {
	for {
		switch p.peek() {
		case ' ', '\n', '\r', '\t':
			p.pos++
		default:
			return
		}
	}
}
func jsonDigit(c byte) bool { return c >= '0' && c <= '9' }
func jsonAlpha(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_' || c == '$'
}
func (p *jsonParser) read(holder int, key string, depth int) value {
	if depth > boundaryDepth {
		p.m.fail("RangeError", "Value exceeds the maximum depth of 256.")
	}
	p.space()
	start := p.pos
	c := p.peek()
	var v value
	switch c {
	case '{', '[':
		delete(p.literals, jsonField{holder, key})
		p.pos++
		p.space()
		array := c == '['
		if array {
			v = p.m.alloc("array")
			if p.eat(']') {
				return v
			}
		} else {
			v = p.m.alloc("object")
			if p.eat('}') {
				return v
			}
		}
		obj := p.m.Heap[v.R]
		for i := 0; ; i++ {
			if array {
				if i > 0 && p.peek() == ']' {
					p.bad("Unexpected comma at the end of array expression")
				}
				p.m.charge(64)
				obj.Items = append(obj.Items, p.read(v.R, strconv.Itoa(i), depth+1))
			} else {
				if p.peek() != '"' {
					if i == 0 {
						p.bad("Expected '}'")
					}
					p.bad("Property name must be a string literal")
				}
				k := p.string()
				p.space()
				if !p.eat(':') {
					p.bad("Expected ':' before value in object property definition")
				}
				p.m.charge(128 + len(k))
				obj.put(k, p.read(v.R, k, depth+1))
			}
			p.space()
			if !p.eat(',') {
				break
			}
			p.space()
		}
		if array {
			if !p.eat(']') {
				p.bad("Expected ']'")
			}
		} else if !p.eat('}') {
			p.bad("Expected '}'")
		}
		return v
	case '"':
		v = str(p.string())
	case '}', ']', ',', ':', '.', '(', ')':
		p.bad("Unexpected token '" + string(c) + "'")
	default:
		switch {
		case p.pos == len(p.text):
			p.bad("Unexpected EOF")
		case c == '-' || jsonDigit(c):
			v = p.number()
		case jsonAlpha(c):
			for jsonAlpha(p.peek()) || jsonDigit(p.peek()) {
				p.pos++
			}
			word := p.text[start:p.pos]
			switch word {
			case "true":
				v = boolean(true)
			case "false":
				v = boolean(false)
			case "null":
				v = value{K: "null"}
			default:
				p.bad(`Unexpected identifier "` + word + `"`)
			}
		default:
			p.bad("Unrecognized token '" + string(c) + "'")
		}
	}
	if p.literals != nil {
		p.m.charge(128)
		p.literals[jsonField{holder, key}] = jsonLiteral{v, p.text[start:p.pos]}
	}
	return v
}
func (p *jsonParser) number() value {
	start := p.pos
	p.eat('-')
	if !jsonDigit(p.peek()) {
		p.bad("Invalid number")
	}
	if !p.eat('0') {
		for jsonDigit(p.peek()) {
			p.pos++
		}
	}
	if p.eat('.') {
		if !jsonDigit(p.peek()) {
			p.bad("Invalid digits after decimal point")
		}
		for jsonDigit(p.peek()) {
			p.pos++
		}
	}
	if p.eat('e') || p.eat('E') {
		if !p.eat('+') {
			p.eat('-')
		}
		if !jsonDigit(p.peek()) {
			p.bad("Unable to parse JSON string")
		}
		for jsonDigit(p.peek()) {
			p.pos++
		}
	}
	n, _ := strconv.ParseFloat(p.text[start:p.pos], 64)
	return num(n)
}
func (p *jsonParser) string() string {
	p.pos++
	start := p.pos
	var b strings.Builder
	for {
		c := p.peek()
		if c < 32 {
			p.bad("Unterminated string")
		}
		p.pos++
		if c == '"' {
			tail := p.text[start : p.pos-1]
			if b.Len() == 0 {
				return tail
			}
			b.WriteString(tail)
			return jsstring.Normalize(b.String())
		}
		if c != '\\' {
			continue
		}
		b.WriteString(p.text[start : p.pos-1])
		c = p.peek()
		if c == 'u' {
			p.pos++
			if len(p.text)-p.pos < 4 {
				p.bad(`\u must be followed by 4 hex digits`)
			}
			n, err := strconv.ParseUint(p.text[p.pos:p.pos+4], 16, 16)
			if err != nil {
				p.bad(`\u must be followed by 4 hex digits`)
			}
			b.WriteString(jsstring.Decode([]uint16{uint16(n)}))
			p.pos += 4
		} else {
			index := strings.IndexByte(`"\/bfnrt`, c)
			if index < 0 {
				p.bad("Invalid escape character " + string(c))
			}
			b.WriteByte("\"\\/\b\f\n\r\t"[index])
			p.pos++
		}
		start = p.pos
	}
}

// Walk a snapshot of the keys, reading each value only at its turn. A reviver
// can change later siblings; only an unchanged primitive gets a source field.
func (p *jsonParser) revive(holder value, key string, depth int) value {
	m := p.m
	if depth > boundaryDepth {
		m.fail("RangeError", "Value exceeds the maximum depth of 256.")
	}
	v := m.boundaryRead(holder, key)
	ctx := m.alloc("object")
	if v.K == "array" || v.K == "object" {
		o := m.Heap[v.R]
		if v.K == "array" {
			n := o.arrayLen()
			for i := 0; i < n; i++ {
				k := strconv.Itoa(i)
				next := p.revive(v, k, depth+1)
				if next.K != "" {
					m.set(v, k, next)
				} else {
					m.deleteProperty(v, k)
				}
			}
		} else {
			for _, k := range m.keys(v) {
				next := p.revive(v, k, depth+1)
				if next.K == "" {
					m.deleteProperty(v, k)
				} else {
					o.put(k, next)
				}
			}
		}
	} else {
		id := holder.R
		if depth == 0 {
			id = 0
		}
		if token, ok := p.literals[jsonField{id, key}]; ok && token.value == v && math.Signbit(token.value.N) == math.Signbit(v.N) {
			m.Heap[ctx.R].put("source", str(token.source))
		}
	}
	return m.boundaryCall(p.reviver, holder, str(key), v, ctx)
}
