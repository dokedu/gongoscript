package engine

import (
	"slices"
	"strconv"
	"strings"
)

func (m *machine) initObjects(root *object) {
	for _, name := range strings.Fields("Object Function Promise String Number Boolean BigInt Error EvalError URIError TypeError RangeError SyntaxError ReferenceError AggregateError Array") {
		c := root.Props[name]
		if c.K == "" {
			continue
		}
		if c.R == 0 {
			c.R = m.alloc("object").R
			root.put(name, c)
		}
		o := m.Heap[c.R]
		proto := o.Props["prototype"]
		if proto.R == 0 {
			proto = m.alloc("object")
		}
		p := m.Heap[proto.R]
		if name == "Object" {
			p.Proto = value{K: "null"}
			for _, k := range strings.Fields("toString valueOf hasOwnProperty propertyIsEnumerable isPrototypeOf toLocaleString") {
				p.hidden(k, native("Object.prototype."+k))
			}
		}
		if name == "Promise" {
			for _, k := range []string{"then", "catch", "finally"} {
				p.hidden(k, native("promise."+k))
			}
		}
		if name == "Error" {
			o.hidden("isError", native("Error.isError"))
		}
		if name == "Array" {
			p.Proto = m.builtinPrototype("Object")
		}
		if name == "Function" {
			p.hidden("bind", native("bind"))
			p.hidden("toString", native("Function.toString"))
			p.hidden("call", native("call"))
			p.hidden("apply", native("apply"))
		}
		p.hidden("constructor", c)
		keys := slices.Clone(o.Keys)
		o.hidden("length", num(1))
		o.hidden("name", str(name))
		o.hidden("prototype", proto)
		o.Keys = []string{"length", "name", "prototype"}
		for _, k := range keys {
			if !slices.Contains(o.Keys, k) {
				o.Keys = append(o.Keys, k)
				o.Hidden[k] = true
			}
		}
		if name == "Object" {
			for _, k := range strings.Fields("freeze seal preventExtensions isFrozen isSealed isExtensible getPrototypeOf create defineProperty defineProperties getOwnPropertyDescriptor getOwnPropertyDescriptors getOwnPropertySymbols getOwnPropertyNames groupBy fromEntries") {
				o.hidden(k, native("Object."+k))
			}
		}
	}
	m.initMetadata(root)
}
func (m *machine) ownNames(v value, symbols bool) []string {
	o := m.metadataObject(v, false)
	var keys []string
	if !symbols {
		if v.K == "array" || v.K == "string" {
			if v.K == "array" {
				for i, x := range o.Items {
					if x.K != "hole" {
						keys = append(keys, strconv.Itoa(i))
					}
				}
			} else {
				n := int(m.get(v, "length").N)
				for i := 0; i < n; i++ {
					keys = append(keys, strconv.Itoa(i))
				}
			}
			keys = append(keys, "length")
		}
		if n, ok := m.typedLength(v); ok {
			m.charge(n * 24)
			for i := 0; i < n; i++ {
				keys = append(keys, strconv.Itoa(i))
			}
		}
		if functionField(v, "name") {
			for _, k := range []string{"length", "name"} {
				if !o.Deleted[k] {
					keys = append(keys, k)
				}
			}
		}
	}
	for _, k := range o.Keys {
		if !functionField(v, k) && metadataSymbolKey(k) == symbols {
			keys = append(keys, k)
		}
	}
	slices.SortStableFunc(keys, func(a, b string) int {
		x, ok := arrayIndex(a)
		y, ok2 := arrayIndex(b)
		if !ok {
			x = 4294967295
		}
		if !ok2 {
			y = 4294967295
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	})
	return keys
}
func (m *machine) objectBuiltin(name string, self value, args []value) (value, bool) {
	a, b := arg(args, 0), arg(args, 1)
	o := m.Heap[a.R]
	if k, ok := strings.CutPrefix(name, "Math."); ok {
		return m.metadataMath(k, args)
	}
	switch name {
	case "require", "import":
		return m.metadataModule(name, a)
	case "metadata.restricted":
		m.fail("TypeError", "Restricted function property.")
	case "Boolean.toString", "Boolean.valueOf":
		if self == m.builtinPrototype("Boolean") {
			self = boolean(false)
		}
		if self.K != "boolean" {
			m.fail("TypeError", "Boolean.prototype."+name[8:]+" requires that 'this' be a Boolean.")
		}
		if name == "Boolean.valueOf" {
			return self, true
		}
		return str(self.text()), true
	case "Object.hasOwn":
		if a.K == "native" || a.K == "closure" || a.K == "bound" || a.K == "class" {
			return boolean(m.metadataOwn(a, m.propertyKey(b))), true
		}
	case "Object.keys":
		if a.K == "bound" {
			var out []value
			for _, k := range o.Keys {
				if !o.Hidden[k] && !metadataSymbolKey(k) {
					out = append(out, str(k))
				}
			}
			return m.array(out), true
		}
	case "Function.toString":
		return str(m.functionSource(self)), true
	case "Error.isError":
		return boolean(strings.HasSuffix(o.Class, "Error")), true
	case "Object.getPrototypeOf":
		if a.nullish() || a.K == "host" {
			d := a.text()
			if a.K == "host" {
				d = "a namespace reference"
			}
			m.fail("TypeError", "Object.getPrototypeOf cannot convert "+d+" to an object.")
		}
		return m.metadataPrototype(a), true
	case "Object.create":
		if a.K == "host" || a.K != "null" && a.R == 0 {
			m.fail("TypeError", "Object prototype may only be an Object or null.")
		}
		v := m.alloc("object")
		m.Heap[v.R].Proto = a
		if b.K != "" {
			m.objectBuiltin("Object.defineProperties", self, []value{v, b})
		}
		return v, true
	case "Object.preventExtensions", "Object.seal", "Object.freeze":
		if a.R != 0 || a.K == "native" {
			o = m.metadataObject(a, true)
			o.NonExtensible = true
			o.Sealed = o.Sealed || name != "Object.preventExtensions"
			o.Frozen = o.Frozen || name == "Object.freeze"
		}
		return a, true
	case "Object.isExtensible":
		return boolean((a.R != 0 || a.K == "native") && !m.metadataObject(a, false).NonExtensible), true
	case "Object.isFrozen":
		return boolean(m.integrity(a, true)), true
	case "Object.isSealed":
		return boolean(m.integrity(a, false)), true
	case "Object.getOwnPropertyNames", "Object.getOwnPropertySymbols":
		m.objectReceiver(name, a)
		out := []value{}
		for _, k := range m.ownNames(a, name == "Object.getOwnPropertySymbols") {
			if name == "Object.getOwnPropertySymbols" {
				out = append(out, value{K: "symbol", S: k})
			} else {
				out = append(out, str(k))
			}
		}
		return m.array(out), true
	case "Object.getOwnPropertyDescriptor":
		m.objectReceiver(name, a)
		return m.descriptor(a, m.propertyKey(b)), true
	case "Object.getOwnPropertyDescriptors":
		m.objectReceiver(name, a)
		out := m.alloc("object")
		for _, k := range m.ownNames(a, false) {
			m.Heap[out.R].put(k, m.descriptor(a, k))
		}
		return out, true
	case "Object.defineProperty":
		m.defineProperty(a, m.propertyKey(b), arg(args, 2))
		return a, true
	case "Object.defineProperties":
		m.defineProperties(a, b)
		return a, true
	case "Object.prototype.hasOwnProperty", "hasOwnProperty", "Object.prototype.propertyIsEnumerable":
		if name == "hasOwnProperty" {
			name = "Object.prototype.hasOwnProperty"
		}
		k := m.propertyKey(a)
		m.objectReceiver(name, self)
		has := m.metadataOwn(self, k)
		if name == "Object.prototype.propertyIsEnumerable" {
			has = has && m.attributes(self, k).enumerable
		}
		return boolean(has), true
	case "Object.prototype.valueOf":
		if self.nullish() {
			m.fail("TypeError", name+" called on null or undefined.")
		}
		return self, true
	case "Object.prototype.isPrototypeOf":
		if self.R == 0 || self.K == "host" {
			desc := m.collectionDescription(self)
			if self.K == "host" {
				desc = "a namespace reference"
			}
			m.fail("TypeError", name+" called on incompatible receiver "+desc+".")
		}
		for i := 0; i < 256 && !a.nullish(); i++ {
			a = m.prototype(a)
			if a == self {
				return boolean(true), true
			}
		}
		return boolean(false), true
	case "Object.prototype.toString", "Object.toString", "Object.prototype.toLocaleString":
		if name == "Object.prototype.toLocaleString" {
			if self.nullish() || self.K == "host" {
				m.fail("TypeError", name+" called on null or undefined.")
			}
			return str(m.stringify(self)), true
		}
		if name == "Object.toString" && strings.HasSuffix(m.Heap[self.R].Class, "Error") {
			return str(m.stringify(self)), true
		}
		label := m.Heap[self.R].Class
		if self.K == "object" && label == "" {
			if p := m.Heap[self.R].Proto; p.R != 0 && m.Heap[p.R].Typed != nil {
				label = m.Heap[p.R].Class
			}
		}
		if label == "Iterator" {
			label = m.Heap[self.R].Name
			if label == "" {
				label = "Generator"
			}
		}
		if label == "" {
			label = map[string]string{"": "Undefined", "null": "Null", "array": "Array", "string": "String", "number": "Number", "boolean": "Boolean", "bigint": "BigInt", "closure": "Function", "native": "Function", "promise": "Promise"}[self.K]
		}
		if strings.HasSuffix(label, "Error") {
			label = "Error"
		}
		if label == "" {
			label = "Object"
		}
		if self.K == "class" || self.K == "bound" {
			label = "Function"
		}
		if self.K == "closure" {
			switch m.instruction(m.Heap[self.R].PC).name {
			case "async", "asyncarrow":
				label = "AsyncFunction"
			case "generator":
				label = "GeneratorFunction"
			case "asyncgenerator":
				label = "AsyncGeneratorFunction"
			}
		}
		if self.K == "symbol" {
			label = "Symbol"
		}
		var tag value
		if !self.nullish() && self.K != "promise" && self.K != "host" {
			tag = m.boundaryRead(self, "Symbol.toStringTag")
			for p := m.prototype(self); p.R != 0 && tag.K != "string"; p = m.prototype(p) {
				if t := m.Heap[p.R].Props["Symbol.toStringTag"]; t.K == "string" {
					tag = t
					break
				}
				if p == m.prototype(p) {
					break
				}
			}
		}
		if !self.nullish() && tag.K == "string" {
			label = tag.S
		}
		return str("[object " + label + "]"), true
	}
	return value{}, false
}
func (m *machine) propertyKey(v value) string {
	if v.K == "symbol" {
		return v.S
	}
	if m.opaque(v) && v.K != "host" {
		return m.stringify(v)
	}
	if v.K == "promise" {
		return "[object Promise]"
	}
	if v.K == "object" || v.K == "array" {
		if m.ownerOf(v, "Symbol.toPrimitive") != nil {
			return m.numericCoerce(v, "string").text()
		}
		for _, k := range []string{"Symbol.toPrimitive", "toString", "valueOf"} {
			if o := m.ownerOf(v, k); o != nil && o.Props[k].K == "closure" {
				var args []value
				if k == "Symbol.toPrimitive" {
					args = []value{str("string")}
				}
				x := m.boundaryCall(o.Props[k], v, args...)
				if x.R == 0 {
					return x.text()
				}
			}
		}
		return m.stringify(v)
	}
	return v.text()
}

func (m *machine) guardCycle(dest value, x value, operation string) {
	if !m.Options.StandardGlobals || dest.R == 0 || x.R == 0 {
		return
	}
	seen := map[int]bool{}
	queue := []value{x}
	for len(queue) > 0 {
		v := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if v.R == dest.R {
			m.fail("TypeError", operation+" result contains a circular value.")
		}
		if v.R == 0 || seen[v.R] || v.K != "array" && v.K != "object" && v.K != "closure" {
			continue
		}
		seen[v.R] = true
		o := m.Heap[v.R]
		for _, k := range o.Keys {
			if item := o.Props[k]; !o.Hidden[k] && item.R != 0 {
				queue = append(queue, item)
			}
		}
		for _, item := range o.Items {
			if item.R != 0 {
				queue = append(queue, item)
			}
		}
	}
}

func (m *machine) objectReceiver(name string, v value) {
	if v.nullish() {
		m.fail("TypeError", name+" cannot convert "+v.text()+" to an object.")
	}
	if v.K == "host" {
		root, _, _ := strings.Cut(v.S, ".")
		m.fail("TypeError", name+" cannot read "+root+": it is a namespace of host functions, not an object.")
	}
}
