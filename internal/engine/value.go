package engine

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

// Object identities are heap indices, including lexical environments and promises.
type value struct {
	K, S string
	N    float64
	R    int
}

type boundFunction struct {
	Target, Receiver value
}

type object struct {
	Trace                         string
	Bound                         *boundFunction
	Fixed, Deleted                map[string]bool
	ClassName, Name               string
	Ctor, Home, Owner             int // Heap indices; constructors are closures.
	Hidden                        map[string]bool
	Proto                         value
	Getters, Setters              map[string]value
	SparseLength                  int
	Typed                         *typedData
	Web                           *webData
	Collection                    *collection
	Generator                     *generator
	Class, Failure                string
	Props                         map[string]value
	Keys                          []string
	Items                         []value
	Parent, PC                    int
	Const                         map[string]bool
	Frozen, Sealed, NonExtensible bool
	Derived, Settled, Rejected    bool
	Result                        value
}

func num(n float64) value { return value{K: "number", N: n} }
func str(s string) value  { return value{K: "string", S: s} }
func boolean(b bool) value {
	if b {
		return value{K: "boolean", N: 1}
	}
	return value{K: "boolean"}
}

func native(s string) value   { return value{K: "native", S: s} }
func (v value) nullish() bool { return v.K == "" || v.K == "null" }
func (v value) truth() bool {
	switch v.K {
	case "bigint":
		return v.S != "0"
	case "", "null":
		return false
	case "number", "boolean":
		return v.N != 0 && !math.IsNaN(v.N)
	case "string":
		return v.S != ""
	}
	return true
}

func (v value) text() string {
	switch v.K {
	case "":
		return "undefined"
	case "null":
		return "null"
	case "symbol":
		return "Symbol(" + v.S + ")"
	case "string", "bigint":
		return v.S
	case "boolean":
		return strconv.FormatBool(v.truth())
	case "number":
		if math.IsInf(v.N, 1) {
			return "Infinity"
		}
		if math.IsInf(v.N, -1) {
			return "-Infinity"
		}
		if v.N == 0 {
			return "0"
		}
		if n := math.Abs(v.N); n < 1e-6 || n >= 1e21 {
			return strings.Replace(strconv.FormatFloat(v.N, 'e', -1, 64), "e-0", "e-", 1)
		}
		return strconv.FormatFloat(v.N, 'f', -1, 64)
	}
	return "[object Object]"
}

func (v value) number() float64 {
	switch v.K {
	case "number", "boolean", "null":
		return v.N
	case "string":
		s := strings.TrimSpace(v.S)
		if s == "" {
			return 0
		}
		if n, e := strconv.ParseFloat(s, 64); e == nil {
			return n
		}
	}
	return math.NaN()
}

func unary(op string, v value) value {
	switch op {
	case "~":
		return num(float64(^int32(v.number())))
	case "!":
		return boolean(!v.truth())
	case "+":
		return num(v.number())
	case "-":
		return num(-v.number())
	case "void":
		return value{}
	case "typeof":
		switch v.K {
		case "":
			return str("undefined")
		case "host":
			if v.hostRoot() {
				return str("object")
			}
			return str("function")
		case "closure", "native", "class", "bound":
			return str("function")
		case "number", "string", "boolean", "bigint", "symbol":
			return str(v.K)
		}
		return str("object")
	}
	panic("invalid unary operator")
}

func (m *machine) binary(op string, a, b value) value {
	if a.K == "number" && b.K == "number" && op != "instanceof" && op != "in" {
		return m.numberBinary(op, a.N, b.N)
	}
	if op == "instanceof" {
		return boolean(m.instanceOf(a, b))
	}
	if op == "in" {
		if m.opaque(a) || b.K == "host" {
			m.invalid("Binary operators require data values.")
		}
		if b.R == 0 && b.K != "native" {
			m.fail("TypeError", "The 'in' operator requires a data object on the right-hand side.")
		}
		k := m.propertyKey(a)
		return boolean(m.has(b, k) || m.ownerOf(b, k) != nil)
	}
	eq := op == "==" || op == "!=" || op == "===" || op == "!=="
	if !eq || len(op) == 2 && a.K != b.K && !a.nullish() && !b.nullish() {
		if (m.opaque(a) || m.opaque(b)) && !(eq && (a.R != 0 || m.opaque(a)) && (b.R != 0 || m.opaque(b))) {
			m.invalid("Binary operators require data values.")
		}
		hint := "number"
		if op == "+" || eq {
			hint = "default"
		}
		if a.K == "array" || a.K == "object" {
			a = m.numericCoerce(a, hint)
		}
		if b.K == "array" || b.K == "object" {
			b = m.numericCoerce(b, hint)
		}
		if !eq && (a.K == "symbol" || b.K == "symbol") {
			if op == "+" && (a.K == "string" || b.K == "string") {
				m.fail("TypeError", "Cannot convert a symbol to a string")
			}
			m.fail("TypeError", "Cannot convert a symbol to a number")
		}
	}
	if op == "+" && (a.K == "string" || b.K == "string") {
		x, y := a.text(), b.text()
		m.charge(len(x) + len(y))
		if len(x) >= 3 && len(y) >= 3 && x[len(x)-3] == 0xed && y[0] == 0xed {
			return str(jsstring.Normalize(x + y))
		}
		return str(x + y)
	}
	if a.K == "bigint" || b.K == "bigint" {
		return m.bigBinary(op, a, b)
	}
	if op == "==" || op == "!=" || op == "===" || op == "!==" {
		eq := a == b
		if len(op) == 2 && a.K != b.K {
			if a.K == "array" || a.K == "object" {
				a = str(m.stringify(a))
			}
			if b.K == "array" || b.K == "object" {
				b = str(m.stringify(b))
			}
			if a.nullish() || b.nullish() {
				eq = a.nullish() && b.nullish()
			} else {
				eq = a.number() == b.number()
			}
		}
		return boolean(eq != (op[0] == '!'))
	}
	x, y := a.number(), b.number()
	if (op == "<" || op == ">" || op == "<=" || op == ">=") && a.K == "string" && b.K == "string" {
		x = float64(slices.Compare(jsstring.Encode(a.S), jsstring.Encode(b.S)))
		y = 0
	}
	return m.numberBinary(op, x, y)
}

func (m *machine) numberBinary(op string, x, y float64) value {
	switch op {
	case "==", "===":
		return boolean(x == y)
	case "!=", "!==":
		return boolean(x != y)
	case "&":
		return num(float64(int32(x) & int32(y)))
	case "|":
		return num(float64(int32(x) | int32(y)))
	case "^":
		return num(float64(int32(x) ^ int32(y)))
	case "<<":
		return num(float64(int32(x) << (uint32(y) & 31)))
	case ">>":
		return num(float64(int32(x) >> (uint32(y) & 31)))
	case ">>>":
		return num(float64(uint32(x) >> (uint32(y) & 31)))
	case "+":
		return num(x + y)
	case "-":
		return num(x - y)
	case "*":
		return num(x * y)
	case "/":
		return num(x / y)
	case "%":
		return num(math.Mod(x, y))
	case "**":
		return num(m.power(x, y))
	case "<":
		return boolean(x < y)
	case ">":
		return boolean(x > y)
	case "<=":
		return boolean(x <= y)
	case ">=":
		return boolean(x >= y)
	}
	panic("invalid binary operator")
}

func (m *machine) alloc(kind string) value {
	m.charge(192)
	v := value{K: kind, R: len(m.Heap)}
	m.Heap = append(m.Heap, m.arena.next())
	return v
}

func (m *machine) array(items []value) value {
	m.charge(len(items) * 64)
	v := m.alloc("array")
	m.Heap[v.R].Items = append([]value(nil), items...)
	return v
}

// Reserve insertion-order keys in small batches. Cap each slice at its
// own boundary so adding more properties cannot overwrite another object.
func (m *machine) reserveKeys(n int) []string {
	if n == 0 || n > 8 {
		return nil
	}
	if len(m.keyTail) < n {
		m.keyTail = make([]string, 127) // Fits a 2 KiB block including allocator metadata on 64-bit Go.
	}
	keys := m.keyTail[:0:n]
	m.keyTail = m.keyTail[n:]
	return keys
}

func (o *object) put(k string, v value) {
	if o.Props == nil {
		o.Props = make(map[string]value)
	}
	if _, ok := o.Props[k]; !ok {
		o.Keys = append(o.Keys, k)
	}
	o.Props[k] = v
}

func (m *machine) scope(parent int) int {
	v := m.alloc("scope")
	m.Heap[v.R].Parent = parent
	return v.R
}

func (m *machine) find(env int, k string) (*object, value) {
	o, v, _ := m.resolve(env, k)
	return o, v
}

func arrayIndex(k string) (int, bool) {
	// Most property names are not indices. Avoid constructing a NumError
	// for every method lookup and formatting each successful index again.
	if len(k) == 0 || k[0] < '0' || k[0] > '9' || (k[0] == '0' && len(k) > 1) {
		return 0, false
	}
	i, err := strconv.Atoi(k)
	return i, err == nil
}

func (m *machine) get(v value, k string) value {
	if v.lazyNamespace() {
		return m.extendNamespace(v, k)
	}
	if x, ok := m.metadataGet(v, k); ok {
		return x
	}
	if v.nullish() {
		m.fail("TypeError", "Cannot read properties of "+v.text()+" (reading '"+k+"').")
	}
	if (v.K == "closure" || v.K == "native") && m.Heap[v.R].Deleted[k] {
		if k == "name" {
			return str("")
		}
		if k == "length" {
			return num(0)
		}
		return value{}
	}
	if v.K == "symbol" {
		if k == "toLocaleString" {
			return native("Symbol.toString")
		}
		return m.get(m.builtinPrototype("Symbol"), k)
	}
	if v.K == "closure" {
		if k == "name" {
			return str(m.Heap[v.R].Name)
		}
		if k == "length" {
			count := 0
			for _, p := range m.instruction(m.Heap[v.R].PC).params {
				if strings.HasPrefix(p, "...") {
					break
				}
				count++
			}
			return num(float64(count))
		}
	}
	if k == "constructor" && v.K == "array" {
		return m.Heap[1].Props["Array"]
	}
	if k == "constructor" && (v.K == "closure" || v.K == "native") {
		return m.Heap[1].Props["Function"]
	}
	if k == "prototype" && v.K == "native" && v.S == "Function" {
		return v
	}
	if v.R != 0 {
		if x, ok := m.Heap[v.R].Props[k]; ok {
			if x.K == "lazyStack" {
				return m.stackString(m.Heap[v.R])
			}
			return x
		}
	}
	if unary("typeof", v).S == "function" {
		if k == "toString" {
			return native("Function.toString")
		}
		if k == "bind" {
			return native("bind")
		}
	}
	if x, ok := m.typedGet(v, k); ok {
		return x
	}
	if x, ok := m.webGet(v, k); ok {
		return x
	}
	if x, ok := m.collectionsGet(v, k); ok {
		return x
	}
	if x, ok := m.numericGet(v, k); ok {
		return x
	}
	if x, ok := m.boundaryGet(v, k); ok {
		return x
	}
	if (k == "call" || k == "apply") && (v.K == "native" || v.K == "closure" || v.K == "host") {
		return native(k)
	}
	if v.K == "generator" {
		g := m.Heap[v.R].Generator
		if k == "next" || k == "return" || k == "throw" {
			return native("generator." + k)
		}
		if k == "Symbol.iterator" && !g.Async || k == "Symbol.asyncIterator" && g.Async {
			return native("identity")
		}
	}
	if k == "constructor" && v.K == "object" && m.Heap[v.R].Class != "" {
		return native(m.Heap[v.R].Class)
	}
	if c := m.Heap[v.R].Collection; c != nil {
		switch k {
		case "size":
			return num(float64(len(c.Slots)))
		case "Symbol.iterator":
			if m.Heap[v.R].Class == "Map" {
				return native("collection.entries")
			}
			return native("collection.values")
		case "getOrInsertComputed":
			return m.Heap[1].Props["__insert"]
		case "forEach":
			return m.Heap[1].Props["__each"]
		case "get", "set", "add", "clear", "has", "delete", "entries", "values", "keys", "getOrInsert":
			return native("collection." + k)
		}
	}
	if method, ok := m.primitiveMethod(v, k); ok {
		return method
	}
	if k == "toString" && v.K == "object" {
		return native("Object.toString")
	}
	if k == "propertyIsEnumerable" || k == "isPrototypeOf" {
		return native("Object.prototype." + k)
	}
	if k == "hasOwnProperty" {
		return native(k)
	}
	if k == "constructor" && v.K == "object" {
		return m.Heap[1].Props["Object"]
	}
	switch v.K {
	case "native":
		if v.S == "Promise" {
			switch k {
			case "withResolvers", "resolve", "reject":
				return native("Promise." + k)
			}
		}
		if k == "name" {
			return str(v.S)
		}
	case "promise":
		switch k {
		case "then", "catch", "finally":
			return m.Heap[1].Props["__"+k]
		}
		m.invalid(unawaited)
	case "host":
		return value{K: "host", S: v.S + "." + k}
	case "array":
		a := m.Heap[v.R].Items
		if k == "length" {
			return num(float64(len(a)))
		}
		if i, ok := arrayIndex(k); ok && i < len(a) {
			if a[i].K == "hole" {
				return value{}
			}
			return a[i]
		}
		switch k {
		case "map", "filter", "reduce", "forEach", "some", "every", "find", "findLast", "findIndex", "findLastIndex", "flatMap", "reduceRight", "sort", "toSorted":
			return m.Heap[1].Props["__"+k]
		case "entries", "keys", "values", "includes", "shift", "unshift", "indexOf", "lastIndexOf", "copyWithin", "fill", "reverse", "toReversed", "with", "at", "flat", "concat", "splice", "toSpliced", "push", "pop", "join", "slice":
			return native("array." + k)
		}
	case "string":
		switch k {
		case "repeat", "trim", "toLowerCase", "toUpperCase", "includes", "startsWith", "endsWith", "split", "slice":
			return native("string." + k)
		}
		i, ok := arrayIndex(k)
		if ok || k == "length" {
			m.charge(len(v.S) * 8)
			units := jsstring.Encode(v.S)
			if k == "length" {
				return num(float64(len(units)))
			}
			if i < len(units) {
				return str(jsstring.Decode(units[i : i+1]))
			}
		}
	}
	return value{}
}

func (m *machine) set(v value, k string, x value) {
	if functionField(v, k) && !m.attributes(v, k).writable {
		m.fail("TypeError", "Cannot assign to read only property '"+k+"'.")
	}
	if v.R != 0 && m.Heap[v.R].Const[k] {
		m.fail("TypeError", "Cannot assign to read only property '"+k+"'.")
	}
	if m.typedSet(v, k, x) || m.collectionsSet(v, k, x) {
		return
	}
	if v.R != 0 {
		obj := m.Heap[v.R]
		if obj.Frozen || obj.Const[k] {
			m.fail("TypeError", "Cannot assign to read only property '"+k+"'.")
		}
		if obj.NonExtensible && !m.has(v, k) {
			m.fail("TypeError", "Cannot add property "+k+", object is not extensible")
		}
	}
	if v.K != "array" && v.K != "object" && v.K != "class" && v.K != "closure" && !(v.K == "native" && v.R != 0) {
		if v.nullish() {
			m.fail("TypeError", "Cannot read properties of "+v.text()+" (reading '"+k+"').")
		}
		if v.K == "host" {
			m.fail("TypeError", "Only data fields may be assigned.")
		}
		if v.K == "promise" {
			if k != "then" && k != "catch" && k != "finally" && !m.has(v, k) {
				m.invalid(unawaited)
			}
			m.Heap[v.R].put(k, x)
			return
		}
		m.fail("TypeError", "Cannot create property '"+k+"' on "+v.K+" '"+v.text()+"'.")
	}
	o := m.Heap[v.R]
	if v.K == "array" {
		i, ok := arrayIndex(k)
		if ok && i < 4294967295 || k == "length" {
			length := i + 1
			if k == "length" {
				f := x.number()
				if f < 0 || f > 4294967295 || math.Trunc(f) != f {
					raise("invalid array length")
				}
				length = int(f)
			} else if i >= 4294967295 {
				raise("invalid index")
			}
			if length > len(o.Items) {
				delta := length - len(o.Items)
				m.charge(delta * 64)
				old := len(o.Items)
				o.Items = append(o.Items, make([]value, delta)...)
				for j := old; j < len(o.Items); j++ {
					o.Items[j].K = "hole"
				}
			}
			if ok {
				o.Items[i] = x
			} else {
				o.Items = o.Items[:length]
			}
			return
		}
	}
	if _, ok := o.Props[k]; !ok {
		m.charge(128 + len(k))
	}
	o.put(k, x)
}

func (m *machine) importData(x any, depth int) value {
	if depth > 256 {
		raise("host value too deeply nested")
	}
	switch x := x.(type) {
	case nil:
		return value{K: "null"}
	case float64:
		return num(x)
	case bool:
		return boolean(x)
	case string:
		m.charge(len(x))
		return str(x)
	case []any:
		m.charge(len(x) * 64)
		a := make([]value, len(x))
		for i, item := range x {
			a[i] = m.importData(item, depth+1)
		}
		return m.array(a)
	case map[string]any:
		if v, ok := m.typedImport(x); ok {
			return v
		}
		v := m.alloc("object")
		for _, k := range slices.Sorted(maps.Keys(x)) {
			m.set(v, k, m.importData(x[k], depth+1))
		}
		return v
	}
	raise(fmt.Sprintf("unsupported host value %T", x))
	return value{}
}

func (m *machine) fromHost(x any) value {
	data, err := json.Marshal(x)
	if err != nil {
		raise(err.Error())
	}
	m.charge(len(data))
	var decoded any
	if err = json.Unmarshal(data, &decoded); err != nil {
		raise(err.Error())
	}
	return m.importData(decoded, 0)
}
