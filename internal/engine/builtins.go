package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

func (m *machine) init() (err error) {
	defer trap(&err)
	m.Heap[0] = &object{}
	root := m.scope(0)
	o := m.Heap[root]
	o.put("true", boolean(true))
	o.put("false", boolean(false))
	o.put("undefined", value{})
	o.put("null", value{K: "null"})
	o.put("this", value{})
	o.put("NaN", num(math.NaN()))
	o.put("Infinity", num(math.Inf(1)))
	for _, name := range []string{"EvalError", "URIError", "String", "Number", "Boolean", "Error", "ReferenceError", "TypeError", "SyntaxError", "RangeError", "AggregateError", "Promise", "__notIterable", "__defaultSort", "__forIn", "__promiseIterable", "BigInt", "parseInt", "parseFloat", "isNaN", "isFinite", "Map", "Set", "__empty", "__describe"} {
		v := native(name)
		if name == "Promise" {
			v.R = m.alloc("object").R
		}
		o.put(name, v)
	}
	for _, group := range []string{"Math fround f16round sign hypot sumPrecise abs floor ceil round min max pow sqrt trunc", "Array isArray of", "Object keys values entries hasOwn is assign", "JSON parse stringify", "console log warn error"} {
		parts := strings.Fields(group)
		v := m.alloc("object")
		if parts[0] == "Object" || parts[0] == "Array" {
			v.K = "native"
			v.S = parts[0]
		}
		o.put(parts[0], v)
		for _, k := range parts[1:] {
			m.Heap[v.R].put(k, native(parts[0]+"."+k))
		}
	}
	if m.Options.StandardGlobals {
		for _, k := range []string{"require", "import", "Function"} {
			o.put(k, native(k))
		}
	}
	m.initSymbols(o)
	m.Heap[o.Props["Math"].R].hidden("Symbol.toStringTag", str("Math"))
	m.Heap[o.Props["JSON"].R].hidden("Symbol.toStringTag", str("JSON"))
	m.Heap[o.Props["Math"].R].put("PI", num(math.Pi))
	for _, name := range names(m.hosts) {
		h := m.hosts[name]
		if h.Namespace != nil {
			if h.Fn != nil || h.Idempotent || h.Async != h.External || (h.Namespace.Resolve == nil) != h.External {
				return fmt.Errorf("invalid namespace %q", name)
			}
		} else if h.External && (h.Fn != nil || !h.Async) {
			return fmt.Errorf("invalid external %q", name)
		} else if !h.External && h.Fn == nil {
			return fmt.Errorf("nil host %q", name)
		}
		obj := o
		path := strings.Split(name, ".")
		for i, k := range path {
			if k == "" {
				return fmt.Errorf("invalid host name %q", name)
			}
			existing, ok := obj.Props[k]
			if i == len(path)-1 {
				if ok {
					return fmt.Errorf("duplicate global %s", name)
				}
				v := value{K: "host", S: name}
				if h.Namespace != nil {
					v.R = m.alloc("host").R
					v.N = namespaceRoot
				}
				obj.put(k, v)
				break
			}
			if !ok {
				existing = m.alloc("host")
				existing.S = strings.Join(path[:i+1], ".")
				obj.put(k, existing)
			}
			if existing.R == 0 || existing.lazyNamespace() || existing.K != "object" && existing.K != "host" {
				return fmt.Errorf("conflicting host %s", name)
			}
			obj = m.Heap[existing.R]
		}
	}
	m.initTyped(o)
	m.initWeb(o)
	m.initCollections(o)
	m.initNumeric(o)
	m.initBoundary(o)
	m.initObjects(o)
	m.Tasks = []*task{{Frames: []frame{{Env: root, Local: root}}}}
	return nil
}

func (m *machine) errorValue(msg string) value {
	v := m.alloc("object")
	m.set(v, "message", str(msg))
	m.set(v, "name", str("Error"))
	return v
}

func arg(args []value, i int) value {
	if i >= len(args) {
		return value{}
	}
	return args[i]
}

func bounds(args []value, n int) (int, int) {
	pos := func(i, def int) int {
		v := arg(args, i)
		if v.K == "" {
			return def
		}
		x := int(v.number())
		if x < 0 {
			x += n
		}
		return min(max(x, 0), n)
	}
	start := pos(0, 0)
	return start, max(start, pos(1, n))
}

func (m *machine) builtin(name string, self value, args []value) value {
	if name == "__promiseIterable" {
		return boolean(arg(args, 0).K != "host" && arg(args, 0).K != "promise")
	}
	if name == "Symbol" {
		m.fail("TypeError", "Symbol is not callable; only Symbol.asyncIterator, Symbol.iterator, Symbol.toPrimitive and Symbol.toStringTag are available.")
	}
	if strings.HasPrefix(name, "Symbol.") {
		return m.symbolMethod(name[7:], self)
	}
	if name == "Object.keys" {
		m.checkNamespace(arg(args, 0))
	}
	if name == "__forIn" {
		v := arg(args, 0)
		m.checkNamespace(v)
		m.boundarySource(v, "for...in")
		if v.nullish() {
			return m.array(nil)
		}
		return m.boundaryEnumerate("Object.keys", args)
	}
	if v := arg(args, 0); name == "Object" && !v.nullish() && (v.K == "host" || v.R == 0 && v.K != "native") {
		kind := v.K
		if kind == "host" {
			kind = "object"
		}
		m.fail("TypeError", "Object("+kind+") wrapper objects are not supported; use the primitive value directly.")
	}
	if arg(args, 0).K == "host" {
		switch name {
		case "Object.isExtensible":
			return boolean(false)
		case "Object.isFrozen", "Object.isSealed":
			return boolean(true)
		}
	}
	if v, ok := m.objectBuiltin(name, self, args); ok {
		return v
	}
	if v, ok := m.typedBuiltin(name, self, args); ok {
		return v
	}
	if v, ok := m.webBuiltin(name, self, args); ok {
		return v
	}
	if v, ok := m.collectionsBuiltin(name, self, args); ok {
		return v
	}
	if v, ok := m.numericBuiltin(name, self, args); ok {
		return v
	}
	if v, ok := m.boundaryBuiltin(name, self, args); ok {
		return v
	}

	a := arg(args, 0)
	b := arg(args, 1)
	if strings.HasPrefix(name, "collection.") {
		return m.collectionMethod(name[11:], self, args)
	}
	if strings.HasPrefix(name, "array.") && self.K != "array" {
		raise("invalid array receiver")
	}
	if strings.HasPrefix(name, "num.") {
		return m.numberMethod(name[4:], self, args)
	}
	if strings.HasPrefix(name, "str.") {
		return m.strMethod(name[4:], self, args)
	}
	switch name {
	case "isNaN":
		return boolean(math.IsNaN(a.number()))
	case "isFinite":
		return boolean(!math.IsNaN(a.number()) && !math.IsInf(a.number(), 0))
	case "parseInt", "parseFloat":
		return m.numberMethod(name, self, args)
	case "Math.hypot":
		n := 0.
		for _, v := range args {
			n = math.Hypot(n, v.number())
		}
		return num(n)
	case "Math.sign":
		n := a.number()
		if n == 0 || math.IsNaN(n) {
			return num(n)
		}
		return num(math.Copysign(1, n))
	case "Math.sumPrecise":
		return m.sum(a)
	case "Math.fround":
		return num(float64(float32(a.number())))
	case "Math.f16round":
		n := a.number()
		if math.Abs(n) >= 65520 {
			return num(math.Copysign(math.Inf(1), n))
		}
		_, exp := math.Frexp(n)
		step := math.Ldexp(1, max(-24, exp-11))
		return num(step * math.RoundToEven(n/step))
	case "BigInt":
		return m.bigValue(m.toBig(a, true))
	case "Number":
		if a.K == "bigint" {
			n, _ := integer(a).Float64()
			return num(n)
		}
		if len(args) == 0 {
			return num(0)
		}
		return num(a.number())
	case "String":
		if len(args) == 0 {
			return str("")
		}
		return str(m.stringify(a))
	case "Boolean":
		return boolean(a.truth())
	case "Function":
		m.fail("TypeError", "The Function constructor is not supported; write the function inline.")
	case "require", "import":
		if a.K != "string" {
			m.fail("TypeError", "Expected a module name")
		}
		m.fail("Error", fmt.Sprintf("Cannot import %q: this runtime doesn't provide it.", a.S))
	case "__empty":
		v := m.alloc("object")
		o := m.Heap[v.R]
		o.Class = a.S
		o.Collection = &collection{Slots: map[value]int{}}
		return v
	case "identity":
		return self
	case "__notIterable":
		m.invalid("value is not iterable")
	case "__describe":
		if a.K == "host" {
			return str("a namespace reference")
		}
		if a.K == "promise" {
			return str("an un-awaited Promise")
		}
		if a.nullish() {
			return str(a.text())
		}
		if a.K == "object" {
			return str(m.collectionDescription(a))
		}
		return str("a " + a.K)
	case "Error", "EvalError", "URIError", "ReferenceError", "TypeError", "SyntaxError", "RangeError", "AggregateError":
		msg := ""
		options := b
		if name == "AggregateError" && a.K == "array" {
			options = arg(args, 2)
			a = b
		}
		if a.K != "" {
			msg = m.stringify(a)
		}
		v := m.exception(name, msg, "ExecutionFailure")
		o := m.Heap[v.R]
		if options.K == "object" && m.has(options, "cause") {
			o.hidden("cause", m.get(options, "cause"))
		}
		if name == "AggregateError" && arg(args, 0).K == "array" {
			o.hidden("errors", args[0])
		}
		return v
	case "Promise.resolve", "Promise.reject":
		if name == "Promise.resolve" && a.K == "promise" {
			return a
		}
		p := m.alloc("promise")
		m.settle(p.R, a, name == "Promise.reject")
		return p
	case "Promise.withResolvers":
		p := m.alloc("promise")
		d := m.alloc("object")
		m.set(d, "promise", p)
		for _, k := range []string{"resolve", "reject"} {
			fn := native(k)
			fn.R = p.R
			m.set(d, k, fn)
		}
		return d
	case "string.repeat":
		count := int(a.number())
		if count < 0 {
			m.fail("RangeError", "invalid repeat count")
		}
		if len(self.S) == 0 {
			return str("")
		}
		if count > m.limits.MaxHeapBytes/len(self.S) {
			panic(ErrHeapLimit)
		}
		m.charge(count * len(self.S))
		return str(strings.Repeat(self.S, count))
	case "Math.abs":
		return num(math.Abs(a.number()))
	case "Math.ceil":
		return num(math.Ceil(a.number()))
	case "Math.floor":
		return num(math.Floor(a.number()))
	case "Math.round":
		return num(math.Floor(a.number() + 0.5))
	case "Math.trunc":
		return num(math.Trunc(a.number()))
	case "Math.pow":
		return num(math.Pow(a.number(), b.number()))
	case "Math.sqrt":
		return num(math.Sqrt(a.number()))
	case "Math.max", "Math.min":
		x := math.Inf(-1)
		if name == "Math.min" {
			x = math.Inf(1)
		}
		for _, v := range args {
			if name == "Math.max" {
				x = math.Max(x, v.number())
			} else {
				x = math.Min(x, v.number())
			}
		}
		return num(x)
	case "Array.isArray":
		return boolean(a.K == "array")
	case "Object.hasOwn":
		return boolean(m.has(a, m.propertyKey(b)))
	case "hasOwnProperty":
		return boolean(m.has(self, a.text()))
	case "Object.is":
		if a.K == "number" && b.K == "number" {
			return boolean(math.IsNaN(a.N) && math.IsNaN(b.N) || a.N == b.N && math.Signbit(a.N) == math.Signbit(b.N))
		}
		return boolean(a == b)
	case "Object":
		if a.nullish() {
			return m.alloc("object")
		}
		return a
	case "Array":
		if len(args) == 1 && a.K == "number" {
			out := m.array(nil)
			m.set(out, "length", a)
			return out
		}
		return m.array(args)
	case "Array.of":
		return m.array(args)
	case "__defaultSort":
		return m.defaultSort(a)
	case "Object.assign":
		for _, v := range args[1:] {
			for _, k := range m.Heap[v.R].Keys {
				m.guardCycle(a, m.Heap[v.R].Props[k], "Object.assign")
				m.set(a, k, m.Heap[v.R].Props[k])
			}
		}
		return a
	case "Object.keys", "Object.values", "Object.entries":
		if a.nullish() {
			m.fail("TypeError", "Cannot convert undefined or null to object")
		}
		var out []value
		for _, k := range m.keys(a) {
			v := str(k)
			if name == "Object.values" {
				v = m.get(a, k)
			} else if name == "Object.entries" {
				v = m.array([]value{v, m.get(a, k)})
			}
			out = append(out, v)
		}
		return m.array(out)
	case "JSON.parse":
		var data any
		m.charge(len(a.S))
		if err := json.Unmarshal([]byte(a.text()), &data); err != nil {
			raise(err.Error())
		}
		return m.importData(data, 0)
	case "JSON.stringify":
		if a.K == "" {
			return value{}
		}
		data, err := json.Marshal(m.export(a, 0))
		if err != nil {
			raise(err.Error())
		}
		m.charge(len(data))
		return str(string(data))
	case "console.log", "console.warn", "console.error":
		var parts []string
		for _, v := range args {
			s := v.text()
			if v.K == "promise" {
				s = "[Promise (await it to get its value)]"
			} else if v.K == "array" || v.K == "object" {
				s = m.builtin("JSON.stringify", value{}, []value{v}).S
			}
			m.charge(len(s) + 16)
			parts = append(parts, s)
		}
		m.charge(16)
		m.Logs = append(m.Logs, strings.Join(parts, " "))
		return value{}
	case "array.push":
		o := m.Heap[self.R]
		m.charge(len(args) * 64)
		o.Items = append(o.Items, args...)
		return num(float64(len(o.Items)))
	case "array.pop":
		o := m.Heap[self.R]
		if len(o.Items) == 0 {
			return value{}
		}
		i := len(o.Items) - 1
		v := o.Items[i]
		o.Items = o.Items[:i]
		return v
	case "array.slice":
		items := m.Heap[self.R].Items
		i, j := bounds(args, len(items))
		return m.array(items[i:j])
	case "array.join":
		sep := ","
		if a.K != "" {
			sep = a.text()
		}
		var out strings.Builder
		for i, v := range m.Heap[self.R].Items {
			if i != 0 {
				m.charge(len(sep))
				out.WriteString(sep)
			}
			if !v.nullish() {
				s := v.text()
				m.charge(len(s))
				out.WriteString(s)
			}
		}
		return str(out.String())
	case "string.trim":
		return str(strings.TrimSpace(self.S))
	case "string.toLowerCase":
		m.charge(len(self.S) * 3)
		return str(strings.ToLower(self.S))
	case "string.toUpperCase":
		m.charge(len(self.S) * 3)
		return str(strings.ToUpper(self.S))
	case "string.includes":
		return boolean(strings.Contains(self.S, a.text()))
	case "string.startsWith":
		return boolean(strings.HasPrefix(self.S, a.text()))
	case "string.endsWith":
		return boolean(strings.HasSuffix(self.S, a.text()))
	case "string.slice":
		m.charge(len(self.S) * 4)
		r := []rune(self.S)
		i, j := bounds(args, len(r))
		return str(string(r[i:j]))
	case "string.split":
		if a.K == "" {
			return m.array([]value{self})
		}
		sep := a.text()
		m.charge((strings.Count(self.S, sep) + 1) * 80)
		parts := strings.Split(self.S, sep)
		out := make([]value, len(parts))
		for i, s := range parts {
			out[i] = str(s)
		}
		return m.array(out)
	}
	if strings.HasPrefix(name, "array.") {
		return m.arrayBuiltin(name, self, args)
	}
	raise("unknown builtin " + name)
	return value{}
}
