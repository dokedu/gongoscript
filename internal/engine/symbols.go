package engine

import "strings"

const unawaited = "This value is an un-awaited Promise; await it first - e.g. `const result = await load(...)`."

func (m *machine) initSymbols(root *object) {
	c := m.alloc("object")
	c.K = "native"
	c.S = "Symbol"
	root.put("Symbol", c)
	o := m.Heap[c.R]
	p := m.alloc("object")
	proto := m.Heap[p.R]
	o.hidden("length", num(0))
	o.hidden("name", str("Symbol"))
	o.hidden("prototype", p)
	for _, k := range strings.Fields("asyncIterator iterator toPrimitive toStringTag") {
		o.hidden(k, value{K: "symbol", S: "Symbol." + k})
	}
	proto.hidden("constructor", c)
	for _, k := range []string{"toString", "valueOf"} {
		proto.hidden(k, native("Symbol."+k))
	}
	m.accessor(p, "description", native("Symbol.description"), "get", true)
	fn := native("Symbol.toPrimitive")
	fn.R = m.alloc("object").R
	m.Heap[fn.R].hidden("name", str("[Symbol.toPrimitive]"))
	proto.hidden("Symbol.toPrimitive", fn)
	proto.hidden("Symbol.toStringTag", str("Symbol"))
}
func (m *machine) symbolMethod(k string, v value) value {
	if v.K != "symbol" {
		m.fail("TypeError", "Symbol.prototype."+k+" requires that 'this' be a Symbol.")
	}
	switch k {
	case "toString":
		return str(v.text())
	case "description":
		return str(v.S)
	}
	return v
}
func (m *machine) opaque(v value) bool {
	if v.K == "object" && m.Heap[v.R].Class == "Iterator" {
		return true
	}
	return v.opaque()
}
func (v value) opaque() bool {
	switch v.K {
	case "host", "promise", "generator", "native", "closure", "class", "bound":
		return true
	}
	return false
}
func (m *machine) memberKey(v, k value) string {
	if v.K == "host" && (k.K == "symbol" || k.K == "number" || k.K == "bigint") {
		name, _, _ := strings.Cut(v.S, ".")
		m.fail("TypeError", name+" paths must use string property names.")
	}
	if v.nullish() {
		if k.K == "array" {
			return m.stringify(k)
		}
		return k.text()
	}
	return m.propertyKey(k)
}
func (m *machine) checkNamespace(v value) {
	if v.K == "host" && v.R == 0 {
		if _, ok := m.hosts[v.S]; !ok {
			m.fail("Error", "No namespace at "+v.S+".")
		}
	}
}

func (m *machine) restrictedCallback(fn value) bool {
	if fn.K == "host" || fn.K == "native" && (fn.S == "Symbol" || strings.HasPrefix(fn.S, "Promise.")) {
		return true
	}
	if fn.K == "closure" {
		o := m.Heap[m.Heap[1].Props["Promise"].R]
		for _, k := range []string{"all", "race", "allSettled", "try", "any"} {
			if o.Props[k] == fn {
				return true
			}
		}
	}
	return false
}
