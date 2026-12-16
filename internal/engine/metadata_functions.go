package engine

import "strings"

func functionField(v value, k string) bool {
	return (k == "length" || k == "name") && (v.K == "native" || v.K == "closure" || v.K == "bound" || v.K == "class")
}

// Most native methods are compact name-only values. Allocate storage only
// when their own properties change; never mutate the shared heap sentinel.
func (m *machine) metadataObject(v value, create bool) *object {
	if v.K != "native" || v.R != 0 {
		return m.Heap[v.R]
	}
	root := m.Heap[1]
	key := "\x00fn:" + v.S
	ref := root.Props[key]
	if ref.R == 0 && create {
		ref = m.alloc("object")
		root.put(key, ref)
	}
	return m.Heap[ref.R]
}

func (m *machine) metadataGet(v value, k string) (value, bool) {
	if v.K == "object" {
		if (k == "clear" || k == "dirxml") && v == m.Heap[1].Props["console"] {
			return native("console." + k), true
		}
		if (k == "name" || k == "length") && v == m.builtinPrototype("Function") {
			if k == "name" {
				return str(""), true
			}
			return num(0), true
		}
		return value{}, false
	}
	if v.K == "native" && v.S == "Function" && k == "prototype" {
		return m.builtinPrototype("Function"), true
	}
	if !functionField(v, k) {
		return value{}, false
	}
	o := m.metadataObject(v, false)
	if x, ok := o.Props[k]; ok {
		return x, true
	}
	if o.Deleted[k] {
		if k == "name" {
			return str(""), true
		}
		return num(0), true
	}
	if v.K == "bound" {
		if k == "name" {
			return str(o.Name), true
		}
		// Follow the chain iteratively so binding an already-bound function
		// cannot cause a Go stack overflow.
		n := 0
		for v.K == "bound" {
			o = m.Heap[v.R]
			if o.Deleted["length"] {
				return num(0), true
			}
			n += len(o.Items)
			v = o.Bound.Target
		}
		return num(max(0, m.get(v, "length").N-float64(n))), true
	}
	if v.K != "native" {
		return value{}, false
	}
	method := v.S[strings.LastIndexByte(v.S, '.')+1:]
	getter := strings.HasPrefix(v.S, "webget.") || strings.Contains(v.S, ".get.") || strings.HasPrefix(v.S, "collection.") && method == "size" || v.S == "Symbol.description"
	if k == "name" {
		if getter {
			return str("get " + method), true
		}
		if strings.HasPrefix(v.S, "webset.") {
			return str("set " + method), true
		}
		if v.S == "Symbol.toPrimitive" {
			return str("[Symbol.toPrimitive]"), true
		}
		if v.S == "array.directJoin" {
			return str("join"), true
		}
		return str(method), true
	}
	if getter {
		return num(0), true
	}
	if x, ok := m.typedGet(v, k); ok {
		return x, true
	}
	if x, ok := m.numericGet(v, k); ok {
		return x, true
	}
	if x, ok := m.boundaryGet(v, k); ok {
		return x, true
	}
	switch method {
	case "toString", "valueOf", "toLocaleString", "trim", "trimStart", "trimEnd", "toLowerCase", "toUpperCase", "toLocaleLowerCase", "toLocaleUpperCase", "normalize", "toWellFormed", "isWellFormed", "clear", "keys", "entries", "values", "pop", "shift", "reverse", "toReversed", "random", "now", "withResolvers":
		if strings.HasPrefix(v.S, "Object.") && (method == "keys" || method == "values" || method == "entries") {
			return num(1), true
		}
		return num(0), true
	case "apply", "slice", "substring", "substr", "split", "replace", "replaceAll", "set", "splice", "toSpliced", "with", "copyWithin", "getOrInsert", "defineProperties", "getOwnPropertyDescriptor", "hasOwn", "assign", "is", "create", "groupBy", "atan2", "imul":
		return num(2), true
	case "defineProperty":
		return num(3), true
	}
	return num(1), true
}

func (m *machine) metadataPrototype(v value) value {
	o := m.Heap[v.R]
	root := m.Heap[1]
	if v.K != "generator" && v.K != "closure" {
		return m.prototype(v)
	}
	if v.K == "generator" && o.Proto.R != 0 {
		return o.Proto
	}
	fn := o
	if v.K == "generator" {
		fn = m.Heap[o.PC]
	}
	kind := m.instruction(fn.PC).name
	async := strings.HasPrefix(kind, "async")
	generator := strings.Contains(kind, "generator")
	if !async && !generator {
		return m.prototype(v)
	}
	// Generator instances inherit the individual function's prototype;
	// generator functions and async functions share family prototypes.
	intrinsic := func(name string, parent value, methods ...string) value {
		key := "\x00proto:" + name
		p := root.Props[key]
		if p.R == 0 {
			p = m.alloc("object")
			obj := m.Heap[p.R]
			obj.Proto = parent
			for _, k := range methods {
				obj.hidden(k, native("generator."+k))
			}
			root.put(key, p)
		}
		return p
	}
	if !generator {
		return intrinsic("AsyncFunction", m.builtinPrototype("Function"))
	}
	parent := m.builtinPrototype("Iterator")
	name := "Generator"
	if async {
		name = "AsyncGenerator"
		parent = intrinsic("AsyncIterator", m.builtinPrototype("Object"))
	}
	family := intrinsic(name, parent, "constructor", "next", "return", "throw")
	fp := intrinsic(name+"Function", m.builtinPrototype("Function"))
	m.Heap[fp.R].hidden("prototype", family)
	m.Heap[family.R].hidden("constructor", fp)
	p := fn.Props["prototype"]
	if p.R != 0 && m.Heap[p.R].Proto.K == "" {
		m.Heap[p.R].Proto = family
	}
	if v.K == "generator" {
		return p
	}
	return fp
}
