package engine

import (
	"strconv"
	"strings"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

// Only key enumeration may inspect a namespace, and only its immediate names.
// Promises have to be awaited before inspecting their data fields.
func (m *machine) boundarySource(v value, site string) {
	switch v.K {
	case "", "null":
		switch site {
		case "for...in", "Object spread", "Object.assign(...)":
			return
		case "Object destructuring":
			m.fail("TypeError", "Cannot destructure "+v.text()+" as it is "+v.text()+".")
		default:
			m.fail("TypeError", site+" cannot convert "+v.text()+" to an object.")
		}
	case "promise":
		m.invalid(site + " received an un-awaited Promise; await it before inspecting the result.")
	case "host", "namespace":
		if site != "Object.keys(...)" && site != "for...in" {
			root, _, _ := strings.Cut(v.S, ".")
			m.invalid(site + " cannot read " + root + ": it is a namespace of host functions, not plain data. Use Object.keys(" + root + ") for its names.")
		}
	}
}

func (m *machine) enumerableKeys(v value) []string {
	if v.lazyNamespace() {
		return m.namespaceKeys(v)
	}
	if v.K == "string" {
		m.charge(24 * len(v.S))
		keys := make([]string, len(jsstring.Encode(v.S)))
		for i := range keys {
			keys[i] = strconv.Itoa(i)
		}
		return keys
	}
	keys := m.keys(v)
	if n, ok := m.typedLength(v); ok && n > 0 && (len(keys) == 0 || keys[0] != "0") {
		m.charge(24 * n)
		indexes := make([]string, n, n+len(keys))
		for i := range indexes {
			indexes[i] = strconv.Itoa(i)
		}
		keys = append(indexes, keys...)
	}
	return keys
}

func (m *machine) boundaryEnumerate(name string, args []value) value {
	v := arg(args, 0)
	if name == "Object.assign" {
		switch v.K {
		case "object", "array", "closure", "class", "promise", "generator", "native", "bound":
		default:
			desc := m.collectionDescription(v)
			if v.K == "host" || v.K == "namespace" {
				desc = "a namespace reference"
			}
			m.fail("TypeError", "Object.assign expects a data object or array target, received "+desc+".")
		}
		for _, src := range args[1:] {
			m.boundarySource(src, "Object.assign(...)")
			keys := m.enumerableKeys(src)
			o := m.Heap[src.R]
			for _, k := range o.Keys {
				if metadataSymbolKey(k) && !o.Hidden[k] {
					keys = append(keys, k)
				}
			}
			for _, k := range keys {
				x := m.boundaryRead(src, k)
				m.guardCycle(v, x, "Object.assign")
				if owner := m.ownerOf(v, k); owner != nil && owner.Setters[k].K != "" {
					m.boundaryCall(owner.Setters[k], v, x)
				} else if v.K == "promise" || v.K == "generator" {
					m.charge(128 + len(k))
					m.Heap[v.R].put(k, x)
				} else {
					m.set(v, k, x)
				}
			}
		}
		return v
	}
	m.boundarySource(v, name+"(...)")
	if name == "Object.hasOwn" {
		k := m.propertyKey(arg(args, 1))
		if v.K == "closure" && (k == "name" || k == "length") {
			return boolean(!m.Heap[v.R].Deleted[k])
		}
		if n, ok := m.typedLength(v); ok {
			if i, index := arrayIndex(k); index {
				return boolean(i < n)
			}
		}
		if v.K == "array" && k == "Symbol.iterator" {
			_, own := m.Heap[v.R].Props[k]
			return boolean(own)
		}
		return boolean(m.has(v, k))
	}
	keys := m.enumerableKeys(v)
	m.charge(48 * len(keys))
	out := make([]value, len(keys))
	var units []uint16
	if v.K == "string" && name != "Object.keys" {
		units = jsstring.Encode(v.S)
	}
	for i, k := range keys {
		if name == "Object.keys" {
			out[i] = str(k)
			continue
		}
		var x value
		if units != nil {
			x = str(jsstring.Decode(units[i : i+1]))
		} else {
			x = m.boundaryRead(v, k)
		}
		if name == "Object.entries" {
			x = m.array([]value{str(k), x})
		}
		out[i] = x
	}
	return m.array(out)
}
