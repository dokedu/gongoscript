package engine

import (
	"math"
	"strings"
	"unicode/utf8"
)

func (m *machine) initCollections(root *object) {
	for _, name := range strings.Fields("__isNamespace __canIterate __delegateReturn __iteratorCallName __checkStringReceiver __installCollections __checkArray __arrayCopyWithin __iteratorHelper __helperSource __checkCallback __checkFrom __collectionCheck __setLikeSize __wrapIterator __isIterator __entryKey __spreadSize __stringIterator __denseArrayCopy") {
		root.put(name, native(name))
	}
	for _, name := range []string{"Array", "Map", "Set", "WeakMap", "WeakSet", "Iterator"} {
		ctor := root.Props[name]
		if ctor.R == 0 {
			ctor = native(name)
			ctor.R = m.alloc("object").R
			root.put(name, ctor)
		}
		proto := m.alloc("object")
		if name == "Array" {
			proto.K = "array"
		}
		c := m.Heap[ctor.R]
		if name != "Array" {
			c.put("length", num(0))
			c.put("name", str(name))
		}
		c.put("prototype", proto)
		c.Hidden = map[string]bool{"name": true, "length": true, "prototype": true, "from": true, "fromAsync": true, "groupBy": true, "isArray": true, "of": true}
		root.put("__proto"+name, proto)
	}
	root.put("__iterProtoArray", root.Props["__protoIterator"])
	helper := m.alloc("object")
	m.Heap[helper.R].Proto = root.Props["__protoIterator"]
	root.put("__iterHelperProto", helper)
}

// Install the prelude closures only after their VM declarations have run.
func (m *machine) installCollections() {
	root := m.Heap[1].Props
	helper := m.Heap[root["__iterHelperProto"].R]
	helper.hidden("next", root["__helperNext"])
	helper.hidden("return", root["__helperReturn"])
	m.Heap[root["__fromAsync"].R].Name = "fromAsync"
	m.Heap[root["__fromAsync"].R].hidden("Symbol.toStringTag", str("AsyncFunction"))
	m.Heap[m.builtinPrototype("String").R].hidden("Symbol.iterator", native("__stringIterator"))
	for _, spec := range []string{
		"Array constructor join toString includes indexOf lastIndexOf at slice concat flat reverse sort toSorted toReversed with push unshift pop shift splice toSpliced fill copyWithin keys values entries map filter forEach some every find findIndex findLast findLastIndex reduce reduceRight flatMap toLocaleString",
		"Map constructor size get has set getOrInsert getOrInsertComputed delete clear keys values entries forEach",
		"Set constructor size has add delete clear values entries keys forEach union intersection difference symmetricDifference isSubsetOf isSupersetOf isDisjointFrom",
		"WeakMap constructor get has delete set getOrInsert getOrInsertComputed",
		"WeakSet constructor has delete add",
		"Iterator next constructor map filter take drop flatMap toArray reduce forEach some every find",
	} {
		fields := strings.Fields(spec)
		name := fields[0]
		p := m.Heap[root["__proto"+name].R]
		p.Hidden = map[string]bool{}
		for _, k := range fields[1:] {
			var fn value
			switch {
			case name == "Array" && k == "join":
				fn = native("array.directJoin")
			case k == "constructor":
				fn = root[name]
			case k == "size":
				p.Getters = map[string]value{"size": native("collection." + name + ".size")}
			case name == "Array":
				fn = root["__"+k]
				if k == "toString" || k == "toLocaleString" {
					fn = root["__array"+k]
				}
				if fn.K == "" {
					fn = native("array." + k)
				}
			case name == "Iterator":
				fn = root["__iter"+k]
				if k == "next" {
					fn = native("iterator.next")
				}
			case k == "getOrInsertComputed":
				fn = root["__insert"+name]
			case k == "forEach":
				fn = root["__each"+name]
			case name == "Set" && k == "keys":
				fn = p.Props["values"]
			case name == "Set" && root["__set"+k].K == "closure":
				fn = root["__set"+k]
			default:
				fn = native("collection." + name + "." + k)
			}
			p.put(k, fn)
			p.Hidden[k] = true
		}
		switch name {
		case "Array", "Set":
			p.put("Symbol.iterator", p.Props["values"])
		case "Map":
			p.put("Symbol.iterator", p.Props["entries"])
		case "Iterator":
			p.put("Symbol.iterator", native("identity"))
		}
	}
}

func (m *machine) collectionsConstructor(name string) bool {
	if name == "Iterator" {
		m.fail("TypeError", "Iterator is abstract; use Iterator.from(...) or a built-in iterator.")
	}
	return name == "WeakMap" || name == "WeakSet"
}
func (m *machine) collectionInputDescription(v value) string {
	if v.K == "host" {
		return "a namespace reference"
	}
	return m.collectionDescription(v)
}

func (m *machine) collectionDescription(v value) string {
	if v.nullish() {
		return v.text()
	}
	switch v.K {
	case "array":
		return "an array"
	case "promise":
		return "an un-awaited Promise"
	case "object":
		if c := m.Heap[v.R].Class; c != "" {
			return "a " + c
		}
		return "a data object"
	case "host":
		if v.R != 0 {
			return "a namespace reference"
		}
		return "a function"
	case "native", "closure", "class", "bound":
		return "a function"
	}
	return "a " + v.K
}
func (m *machine) incompatible(class, k string, v value) {
	m.fail("TypeError", class+".prototype."+k+" called on incompatible receiver "+m.collectionDescription(v)+".")
}

func (m *machine) collectionsGet(v value, k string) (value, bool) {
	root := m.Heap[1].Props
	o := m.Heap[v.R]
	var p value
	switch {
	case v.K == "object" && o.Proto.K == "null":
		return value{}, true
	case v.K == "array":
		if k == "length" {
			return num(float64(o.arrayLen())), true
		}
		p = o.Proto
		if p.K == "" {
			p = root["__protoArray"]
		}
		if i, ok := arrayIndex(k); ok {
			if i < len(o.Items) && o.Items[i].K != "hole" {
				return o.Items[i], true
			}
			if p.R != v.R && p.K == "array" {
				return m.Heap[p.R].arrayValue(i), true
			}
		}
	case v.K == "string" && k == "Symbol.iterator":
		return native("__stringIterator"), true
	case o.Collection != nil:
		if k == "size" && (o.Class == "Set" || o.Class == "Map") {
			return num(float64(len(o.Collection.Slots))), true
		}
		p = o.Proto
	case v.K == "generator" && !o.Generator.Async:
		if k == "next" || k == "throw" || k == "return" {
			return value{}, false
		}
		p = root["__protoIterator"]
	case o.Class == "Iterator":
		if k == "toString" {
			return native("iterator.toString"), true
		}
		p = o.Proto
	default:
		return value{}, false
	}
	for depth := 0; p.R != 0 && p != v && depth < 256; depth++ {
		parent := m.Heap[p.R]
		if x, ok := parent.Props[k]; ok {
			return x, true
		}
		p = parent.Proto
	}
	// Do not leak methods of the other collection classes through legacy lookup.
	if o.Collection != nil {
		switch k {
		case "size", "Symbol.iterator", "getOrInsertComputed", "forEach", "get", "set", "add", "clear", "has", "delete", "entries", "values", "keys", "getOrInsert":
			return value{}, true
		}
	}
	return value{}, false
}

func (m *machine) collectionsBuiltin(name string, self value, args []value) (value, bool) {
	a, b := arg(args, 0), arg(args, 1)
	switch name {
	case "__isNamespace":
		return boolean(a.K == "host"), true
	case "__canIterate":
		return boolean(a.K != "host" && a.K != "promise" && !a.nullish()), true
	case "__defaultSort":
		if b.S == "toSorted" {
			return m.sortArray(a, "toSorted"), true
		}
	case "__delegateReturn":
		return m.delegateReturn(a), true
	case "__iteratorCallName":
		return str(m.iteratorCallName(a.S)), true
	case "__checkStringReceiver":
		if a.nullish() || a.K == "namespace" || a.K == "host" && a.R != 0 {
			m.fail("TypeError", "Array.prototype.toString called on null or undefined.")
		}
		return value{}, true
	case "__notIterable":
		if b.K == "string" {
			m.invalid(b.S)
		}
		if len(m.Tasks) > 0 {
			fs := m.Tasks[0].Frames
			if len(fs) > 1 {
				caller := fs[len(fs)-2]
				if caller.Function != 0 && m.Heap[caller.Function].Name == "__collect" {
					m.invalid("Spread requires a synchronous iterable.")
				}
				if caller.PC > 0 && caller.PC < len(library)+len(m.code) {
					ins := m.instruction(caller.PC)
					if ins.op == opFn && strings.HasPrefix(ins.name, "#pattern") {
						m.invalid("Array destructuring requires a supported iterable value.")
					}
				}
			}
		}
		m.invalid("for...of requires an iterable value, received " + m.collectionInputDescription(a) + ".")
	case "__installCollections":
		m.installCollections()
		return value{}, true
	case "__empty":
		switch a.S {
		case "Map", "Set", "WeakMap", "WeakSet":
		default:
			m.fail("TypeError", "Invalid collection")
		}
		v := m.alloc("object")
		o := m.Heap[v.R]
		o.Class = a.S
		o.Proto = m.Heap[1].Props["__proto"+a.S]
		o.Collection = &collection{Slots: map[value]int{}}
		return v, true
	case "Map", "Set", "WeakMap", "WeakSet", "Iterator":
		if (name == "WeakMap" || name == "WeakSet") && len(m.Tasks) > 0 {
			if pc := m.Tasks[0].frame().PC; pc > 0 {
				ins := m.instruction(pc - 1)
				if ins.op == opNew || ins.op == opSpreadCall && ins.name == "new" {
					return m.boundaryCall(m.Heap[1].Props["__new"+name], value{}, a), true
				}
			}
		}
		m.fail("TypeError", "Constructor "+name+" requires 'new'.")
	case "__collectionCheck":
		if b.S == "Set" && len(args) > 3 && args[3].K == "host" {
			m.fail("TypeError", "Set."+args[2].S+" expects a Set-like object.")
		}
		m.checkCollection(a, b.S, arg(args, 2).S, arg(args, 3))
		return value{}, true
	case "__setLikeSize":
		n := a.number()
		if math.IsNaN(n) {
			m.fail("TypeError", "Set."+b.S+" received a Set-like object with an invalid size.")
		}
		if math.Trunc(n) < 0 {
			m.fail("RangeError", "Set."+b.S+" received a Set-like object with a negative size.")
		}
		return num(math.Trunc(n)), true
	case "__entryKey":
		return str(m.propertyKey(a)), true
	case "__checkArray":
		if a.K != "array" {
			m.incompatible("Array", b.S, a)
		}
		if len(args) > 2 {
			m.checkCollectionCallback("Array."+b.S, args[2])
		}
		n := m.Heap[a.R].arrayLen()
		if n > maxMaterializedArray && b.S == "map" {
			m.fail("RangeError", "Invalid array length.")
		}
		if b.S == "sort" {
			m.checkArrayMutation(m.Heap[a.R], n, false)
			if n > maxMaterializedArray {
				m.fail("RangeError", "Out of memory")
			}
		}
		return num(float64(n)), true
	case "__checkCallback":
		m.checkCollectionCallback(a.S, b)
		return value{}, true
	case "__checkFrom":
		if a.K == "host" || a.K == "promise" || a.nullish() || a.K != "array" && a.K != "object" && a.K != "generator" && a.K != "string" && unary("typeof", a).S != "function" && !b.truth() {
			if b.truth() && !a.nullish() {
				return num(0), true
			}
			msg := "Array.from expects an iterable or array-like value, received " + m.collectionInputDescription(a) + "."
			if b.truth() {
				msg = "Array.fromAsync expects an iterable or array-like value."
			}
			m.fail("TypeError", msg)
		}
		return value{}, true
	case "__denseArrayCopy":
		if a.K != "array" {
			m.incompatible("Array", "toSorted", a)
		}
		o := m.Heap[a.R]
		return m.arrayCopy(o, 0, o.arrayLen(), true), true
	case "__arrayCopyWithin":
		return m.arrayBuiltin("array.copyWithin", a, args[1:]), true
	case "__spreadSize":
		if a.K == "array" {
			m.checkArraySize(m.Heap[a.R].arrayLen())
		}
		return value{}, true
	case "__isIterator":
		return boolean(m.Heap[a.R].Class == "Iterator" || a.K == "generator" && !m.Heap[a.R].Generator.Async), true
	case "__iteratorHelper":
		if a.K != "generator" {
			m.incompatible("Iterator", "next", a)
		}
		helper := m.alloc("object")
		o := m.Heap[helper.R]
		o.Class = "Iterator"
		o.Result = a
		o.Proto = m.Heap[1].Props["__iterHelperProto"]
		return helper, true
	case "__helperSource":
		o := m.Heap[a.R]
		if o.Class != "Iterator" || o.Result.K != "generator" {
			m.incompatible("Iterator", b.S, a)
		}
		return o.Result, true
	case "__wrapIterator":
		if a.K != "object" {
			m.incompatible("Iterator", "next", a)
		}
		o := m.Heap[a.R]
		o.Class = "Iterator"
		o.Proto = m.Heap[1].Props["__protoIterator"]
		return a, true
	case "__stringIterator":
		return m.newCollectionIterator(str(self.text()), "values"), true
	case "array.directJoin":
		return m.arrayBuiltin("array.join", self, args), true
	case "array.join":
		if self.K == "array" && len(args) == 0 {
			return str(m.arrayString(self, nil)), true
		}
	case "iterator.next":
		return m.collectionNext(self), true
	case "iterator.toString":
		return str("[object " + m.iteratorTag(self) + "]"), true
	case "Array":
		if len(args) == 1 && a.K == "number" {
			if a.N < 0 || a.N > maxMaterializedArray || math.Trunc(a.N) != a.N {
				m.fail("RangeError", "Invalid array length.")
			}
			out := m.array(nil)
			m.resizeArray(m.Heap[out.R], int(a.N))
			return out, true
		}
		return m.array(args), true
	}
	if strings.HasPrefix(name, "array.") {
		return m.arrayBuiltin(name, self, args), true
	}
	if strings.HasPrefix(name, "collection.") {
		class, k, ok := strings.Cut(name[11:], ".")
		if ok {
			m.checkCollection(self, class, k, a)
			switch k {
			case "size":
				return num(float64(len(m.Heap[self.R].Collection.Slots))), true
			case "entries", "keys", "values":
				return m.newCollectionIterator(self, k), true
			}
			return m.collectionMethod(k, self, args), true
		}
	}
	return value{}, false
}

func (m *machine) checkCollection(v value, class, k string, key value) {
	o := m.Heap[v.R]
	if o.Collection == nil || o.Class != class {
		m.incompatible(class, k, v)
	}
	if (class == "WeakMap" || class == "WeakSet") && (k == "set" || k == "add" || strings.HasPrefix(k, "getOrInsert")) {
		switch key.K {
		case "object", "array", "generator", "closure", "bound", "class", "native", "host", "promise", "symbol":
			return
		}
		msg := "Invalid value used as weak map key: "
		if class == "WeakSet" {
			msg = "Invalid value used in weak set: "
		}
		m.fail("TypeError", msg+m.collectionDescription(key)+" cannot be held weakly.")
	}
}

// Iterator state is stored in the heap so suspension and snapshots preserve
// both the cursor and the identity of the collection being traversed.
func (m *machine) newCollectionIterator(src value, mode string) value {
	typ := m.Heap[src.R].Class
	if src.K == "array" || m.Heap[src.R].Typed != nil {
		typ = "Array"
	} else if src.K == "string" {
		typ = "String"
	}
	v := m.alloc("object")
	o := m.Heap[v.R]
	o.Class = "Iterator"
	o.Proto = m.Heap[1].Props["__protoIterator"]
	o.Name = typ + " Iterator"
	o.Result = src
	o.Parent = 0
	if mode == "keys" {
		o.Parent = 1
	} else if mode == "entries" {
		o.Parent = 2
	}
	return v
}
func (m *machine) iteratorTag(v value) string {
	if tag := m.Heap[v.R].Name; tag != "" {
		return tag
	}
	return "Iterator"
}
func (m *machine) collectionNext(v value) value {
	it := m.Heap[v.R]
	src := it.Result
	if it.Class != "Iterator" || src.K == "" {
		m.incompatible("Iterator", "next", v)
	}
	o := m.Heap[src.R]
	var k, x value
	done := true
	if it.PC >= 0 {
		i := it.PC
		switch src.K {
		case "string":
			if i < len(src.S) {
				_, size := utf8.DecodeRuneInString(src.S[i:])
				x = str(src.S[i : i+size])
				it.PC += size
				done = false
			}
		case "array":
			if i < o.arrayLen() {
				k = num(float64(i))
				x = o.arrayValue(i)
				it.PC++
				done = false
			}
		default:
			if n, ok := m.typedLength(src); ok {
				if i < n {
					k = num(float64(i))
					x = m.typedAt(src, i)
					it.PC++
					done = false
				}
				break
			}
			c := o.Collection
			if c == nil {
				m.incompatible("Iterator", "next", v)
			}
			for i < len(c.Keys) && c.Keys[i].K == "hole" {
				i++
			}
			if i < len(c.Keys) {
				k, x = c.Keys[i], c.Values[i]
				it.PC = i + 1
				done = false
			}
		}
	}
	if done {
		it.PC = -1
	} else if it.Parent == 1 {
		x = k
	} else if it.Parent == 2 {
		x = m.array([]value{k, x})
	}
	out := m.alloc("object")
	r := m.Heap[out.R]
	r.put("value", x)
	r.put("done", boolean(done))
	return out
}

// An iterator record captures next now, but diagnoses a non-callable next on
// the first step. Retain the source binding of the call that made the record.
func (m *machine) iteratorCallName(fallback string) string {
	if len(m.Tasks) > 0 {
		frames := m.Tasks[0].Frames
		for i := len(frames) - 1; i >= 0; i-- {
			pc := frames[i].PC
			if pc > len(library) && pc <= len(library)+len(m.code) {
				if name := m.instruction(pc - 1).callee; name != "" {
					return name
				}
				break
			}
		}
	}
	return fallback
}

func (m *machine) checkCollectionCallback(site string, fn value) {
	if m.restrictedCallback(fn) {
		m.fail("TypeError", site+" cannot use this callable as a callback; wrap it in an arrow function, e.g. (value) => fn(value).")
	}
	if unary("typeof", fn).S != "function" {
		m.fail("TypeError", site+" expects a function callback.")
	}
}

// A completed return() in yield* returns from the enclosing generator, not
// just from __delegate. Resume the caller at the VM's return continuation;
// the ordinary completion machinery then unwinds any surrounding finally.
func (m *machine) delegateReturn(x value) value {
	t := m.Tasks[0]
	if t.Generator != 0 && len(t.Frames) >= 2 && t.frame().Function == m.Heap[1].Props["__delegate"].R {
		t.Frames[len(t.Frames)-2].PC = len(library) + len(m.code) - 1
	}
	return x
}
