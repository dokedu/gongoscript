package engine

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

const bigJSONError = "Do not know how to serialize a BigInt; convert it first, e.g. `String(n)`."

func boundaryError(o *object) bool { return o.Failure != "" || strings.HasSuffix(o.Class, "Error") }

func (m *machine) jsonCallback(site string, fn value) bool {
	root := m.Heap[1].Props
	forbidden := fn == root["Symbol"] || fn.K == "host" || fn.K == "namespace" || fn.K == "native" && strings.HasPrefix(fn.S, "Promise.")
	if fn.K == "closure" {
		promise := m.Heap[root["Promise"].R]
		for _, k := range []string{"all", "any", "race", "allSettled", "try"} {
			if promise.Props[k] == fn {
				forbidden = true
				break
			}
		}
	}
	if forbidden {
		m.fail("TypeError", site+" cannot use this callable as a callback; wrap it in an arrow function, e.g. (value) => fn(value).")
	}
	return fn.K == "native" || fn.K == "closure" || fn.K == "bound"
}

func (m *machine) boundaryRead(v value, k string) value {
	if v.K == "array" {
		if i, ok := arrayIndex(k); ok {
			if x := m.Heap[v.R].arraySlot(i); x.K != "hole" {
				return x
			}
		}
	}
	if o := m.ownerOf(v, k); o != nil {
		if get := o.Getters[k]; get.K != "" {
			return m.boundaryCall(get, v)
		}
		if x := o.Props[k]; x.K != "" || o == m.Heap[v.R] {
			return x
		}
	}
	return m.get(v, k)
}

func (m *machine) toJSON(v value, key string) value {
	switch v.K {
	case "object", "array", "bigint", "closure", "generator":
		fn := m.boundaryRead(v, "toJSON")
		if fn.K == "closure" || fn.K == "native" || fn.K == "bound" {
			return m.boundaryCall(fn, v, str(key))
		}
		if fn.K == "" && m.Heap[v.R].Web != nil {
			if x, ok := m.webJSON(v); ok {
				return x
			}
		}
	}
	return v
}
func (m *machine) boundaryKeys(v value) []string {
	o := m.Heap[v.R]
	keys := m.enumerableKeys(v)
	out := keys[:0]
	for _, k := range keys {
		if !o.Hidden[k] && (!boundaryError(o) || k != "stack" && k != "message" && k != "name") {
			out = append(out, k)
		}
	}
	if boundaryError(o) {
		out = append([]string{"name", "message"}, out...)
	}
	return out
}

type boundaryWriter struct {
	m        *machine
	b        strings.Builder
	path     map[int]bool
	gap      string
	replacer value
	allow    []string
}

func (w *boundaryWriter) write(s string) { w.m.charge(len(s)); w.b.WriteString(s) }
func (w *boundaryWriter) quote(s string) {
	w.write(`"`)
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 32 && c != '"' && c != '\\' && !(c == 0xed && i+2 < len(s) && s[i+1]&0xe0 == 0xa0) {
			continue
		}
		w.write(s[start:i])
		switch c {
		case '"', '\\':
			w.write(`\` + string(c))
		case '\n':
			w.write(`\n`)
		case '\t':
			w.write(`\t`)
		case '\r':
			w.write(`\r`)
		case '\b':
			w.write(`\b`)
		case '\f':
			w.write(`\f`)
		default:
			n := int(c)
			if c == 0xed {
				n = int(jsstring.Encode(s[i : i+3])[0])
				i += 2
			}
			const hex = "0123456789abcdef"
			w.write(string([]byte{'\\', 'u', hex[n>>12], hex[n>>8&15], hex[n>>4&15], hex[n&15]}))
		}
		start = i + 1
	}
	w.write(s[start:])
	w.write(`"`)
}
func (w *boundaryWriter) indent(depth int) {
	if w.gap != "" {
		w.write("\n")
		w.write(strings.Repeat(w.gap, depth))
	}
}

func (m *machine) stringifyJSON(input, replace, space value) value {
	w := boundaryWriter{m: m, path: make(map[int]bool)}
	if m.jsonCallback("JSON.stringify", replace) {
		w.replacer = replace
	}
	if replace.K == "array" {
		w.allow = []string{}
		seen := map[string]bool{}
		for _, item := range m.Heap[replace.R].Items {
			if item.K == "string" || item.K == "number" {
				k := item.text()
				if !seen[k] {
					m.charge(48)
					w.allow = append(w.allow, k)
					seen[k] = true
				}
			}
		}
	}
	if space.K == "number" && space.N > 0 {
		w.gap = strings.Repeat(" ", int(min(space.N, 10)))
	}
	if space.K == "string" {
		units := jsstring.Encode(space.S[:min(len(space.S), 10*utf8.UTFMax)])
		w.gap = jsstring.Decode(units[:min(10, len(units))])
	}
	var holder value
	if w.replacer.K != "" {
		holder = m.alloc("object")
		m.Heap[holder.R].put("", input)
	}
	v := w.transform(holder, "", input, 0)
	if boundaryOmit(v) {
		return value{}
	}
	w.json(v, 0)
	return str(w.b.String())
}
func boundaryOmit(v value) bool {
	switch v.K {
	case "", "hole", "native", "closure", "host", "bound", "namespace", "class":
		return true
	}
	return false
}
func (w *boundaryWriter) transform(holder value, key string, v value, depth int) value {
	if depth > boundaryDepth {
		w.m.fail("RangeError", "Value exceeds the maximum depth of 256.")
	}
	v = w.m.toJSON(v, key)
	if w.replacer.K != "" {
		v = w.m.boundaryCall(w.replacer, holder, str(key), v)
	}
	return v
}
func (w *boundaryWriter) json(v value, depth int) {
	m := w.m
	switch v.K {
	case "string":
		w.quote(v.S)
	case "number":
		if math.IsInf(v.N, 0) || math.IsNaN(v.N) {
			w.write("null")
		} else {
			w.write(v.text())
		}
	case "boolean", "null":
		w.write(v.text())
	case "bigint":
		m.fail("TypeError", bigJSONError)
	case "object", "array", "generator":
		if w.path[v.R] {
			m.fail("TypeError", "Converting circular structure to JSON")
		}
		w.path[v.R] = true
		if v.K == "array" && m.Heap[v.R].Class != "Arguments" {
			n := int(m.get(v, "length").N)
			w.write("[")
			for i := 0; i < n; i++ {
				if i != 0 {
					w.write(",")
				}
				w.indent(depth + 1)
				key := strconv.Itoa(i)
				item := m.Heap[v.R].arraySlot(i)
				if item.K == "hole" {
					item = value{}
				}
				w.json(w.transform(v, key, item, depth+1), depth+1)
			}
			if n > 0 {
				w.indent(depth)
			}
			w.write("]")
		} else {
			keys := w.allow
			if keys == nil {
				keys = m.boundaryKeys(v)
			}
			w.write("{")
			first := true
			for _, key := range keys {
				x := w.transform(v, key, m.boundaryRead(v, key), depth+1)
				if boundaryOmit(x) {
					continue
				}
				if !first {
					w.write(",")
				}
				first = false
				w.indent(depth + 1)
				w.quote(key)
				w.write(":")
				if w.gap != "" {
					w.write(" ")
				}
				w.json(x, depth+1)
			}
			if !first {
				w.indent(depth)
			}
			w.write("}")
		}
		delete(w.path, v.R)
	case "symbol", "promise":
		w.write("{}")
	default:
		w.write("null")
	}
}
