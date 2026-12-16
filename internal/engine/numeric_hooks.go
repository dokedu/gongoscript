package engine

import (
	"math"
	"strings"
)

func (m *machine) initNumeric(root *object) {
	m.Heap[root.Props["Math"].R].hidden("E", num(math.E))
	for _, name := range []string{"Number", "BigInt"} {
		ctor := root.Props[name]
		if ctor.R == 0 {
			ctor.R = m.alloc("object").R
			root.put(name, ctor)
		}
		c := m.Heap[ctor.R]
		proto := c.Props["prototype"]
		if proto.R == 0 {
			proto = m.alloc("object")
			c.hidden("prototype", proto)
		}
		p := m.Heap[proto.R]
		p.hidden("constructor", ctor)
		if name == "BigInt" {
			for _, k := range []string{"asIntN", "asUintN"} {
				c.hidden(k, native("BigInt."+k))
			}
			for _, k := range []string{"toLocaleString", "toString", "valueOf"} {
				p.hidden(k, native("big."+k))
			}
			continue
		}
		for _, k := range []string{"toExponential", "toFixed", "toPrecision", "toString", "valueOf", "toLocaleString"} {
			p.hidden(k, native("num."+k))
		}
		for _, k := range []string{"isFinite", "isInteger", "isNaN", "isSafeInteger"} {
			c.hidden(k, native("num."+k))
		}
		for _, k := range []string{"parseFloat", "parseInt"} {
			c.hidden(k, root.Props[k])
		}
		for _, constant := range []struct {
			name string
			n    float64
		}{
			{"MAX_VALUE", math.MaxFloat64}, {"MIN_VALUE", math.SmallestNonzeroFloat64},
			{"NaN", math.NaN()}, {"NEGATIVE_INFINITY", math.Inf(-1)}, {"POSITIVE_INFINITY", math.Inf(1)},
			{"MAX_SAFE_INTEGER", 1<<53 - 1}, {"MIN_SAFE_INTEGER", 1 - 1<<53}, {"EPSILON", 0x1p-52},
		} {
			c.hidden(constant.name, num(constant.n))
			if c.Const == nil {
				c.Const = map[string]bool{}
			}
			if c.Fixed == nil {
				c.Fixed = map[string]bool{}
			}
			c.Const[constant.name] = true
			c.Fixed[constant.name] = true
		}
	}
}

func (m *machine) numericGet(v value, k string) (value, bool) {
	switch v.K {
	case "number", "bigint":
		name := "Number"
		if v.K == "bigint" {
			name = "BigInt"
		}
		ctor := m.Heap[1].Props[name]
		proto := m.Heap[ctor.R].Props["prototype"]
		x, ok := m.Heap[proto.R].Props[k]
		return x, ok
	case "native":
		if k != "name" && k != "length" {
			return value{}, false
		}
		if k == "length" && v.S == "parseInt" {
			return num(2), true
		}
		if k == "length" && (v.S == "parseFloat" || v.S == "isNaN" || v.S == "isFinite") {
			return num(1), true
		}
		prefix, method, _ := strings.Cut(v.S, ".")
		if prefix != "num" && prefix != "big" && prefix != "BigInt" && prefix != "Math" {
			return value{}, false
		}
		if k == "name" {
			return str(method), true
		}
		if k == "length" {
			switch method {
			case "asIntN", "asUintN", "pow", "min", "max", "hypot":
				return num(2), true
			case "toLocaleString", "valueOf":
				return num(0), true
			case "toString":
				if prefix == "big" {
					return num(0), true
				}
			}
			return num(1), true
		}
	}
	return value{}, false
}

// Primitive arguments take the direct path. Object conversion runs user
// methods through the VM, preserving thrown errors and receiver identity.
func (m *machine) numericPrimitive(v value) value { return m.numericCoerce(v, "number") }

func (m *machine) numericCoerce(v value, hint string) value {
	if v.K != "object" && v.K != "array" {
		return v
	}
	keys := [3]string{"Symbol.toPrimitive", "valueOf", "toString"}
	if hint == "string" || hint == "default" && m.Heap[v.R].Class == "Date" {
		keys[1], keys[2] = keys[2], keys[1]
	}
	for _, k := range keys {
		fn := m.get(v, k)
		if owner := m.ownerOf(v, k); owner != nil {
			if getter := owner.Getters[k]; getter.K != "" {
				fn = m.boundaryCall(getter, v)
			} else if fn.K == "" {
				fn = owner.Props[k]
			}
		}
		if fn.K != "native" && fn.K != "closure" {
			if k == "Symbol.toPrimitive" && !fn.nullish() {
				m.fail("TypeError", "Symbol.toPrimitive must be a function.")
			}
			continue
		}
		var x value
		if k == "Symbol.toPrimitive" {
			x = m.boundaryCall(fn, v, str(hint))
		} else {
			x = m.boundaryCall(fn, v)
		}
		switch x.K {
		case "", "null", "boolean", "bigint", "number", "string", "symbol":
			return x
		}
		if k == "Symbol.toPrimitive" {
			break
		}
	}
	m.fail("TypeError", "Cannot convert object to primitive value.")
	return value{}
}

func (m *machine) numericFloat(v value) float64 {
	v = m.numericPrimitive(v)
	switch v.K {
	case "bigint":
		m.fail("TypeError", "Cannot convert a BigInt value to a number.")
	case "symbol":
		m.fail("TypeError", "Cannot convert a symbol to a number.")
	case "string":
		return parseDecimal(v.S, false)
	}
	return v.number()
}
func (m *machine) numericIndex(v value) float64 {
	n := m.numericFloat(v)
	if math.IsNaN(n) {
		return 0
	}
	return math.Trunc(n)
}

func (m *machine) numericBuiltin(name string, self value, args []value) (value, bool) {
	a := arg(args, 0)
	switch name {
	case "Number":
		if len(args) == 0 {
			return num(0), true
		}
		a = m.numericPrimitive(a)
		if a.K == "bigint" {
			n, _ := integer(a).Float64()
			return num(n), true
		}
		return num(m.numericFloat(a)), true
	case "BigInt":
		return m.bigValue(m.toBig(a, true)), true
	case "BigInt.asUintN", "BigInt.asIntN":
		return m.bigWidth(name == "BigInt.asIntN", a, arg(args, 1)), true
	case "isNaN":
		return boolean(math.IsNaN(m.numericFloat(a))), true
	case "isFinite":
		x := m.numericFloat(a)
		return boolean(!math.IsInf(x, 0) && !math.IsNaN(x)), true
	case "parseInt", "parseFloat":
		return m.numberMethod(name, self, args), true
	case "num.isInteger", "num.isSafeInteger", "num.isNaN", "num.isFinite", "num.parseFloat", "num.parseInt":
		return m.numberMethod(name[4:], self, args), true
	}
	if k, ok := strings.CutPrefix(name, "Math."); ok {
		return m.mathBuiltin(k, args), true
	}
	prefix, k, _ := strings.Cut(name, ".")
	if prefix == "big" || prefix == "num" {
		if prefix == "big" && self.K != "bigint" {
			m.fail("TypeError", "BigInt.prototype."+k+" requires that 'this' be a BigInt.")
		}
		if prefix == "num" && self.K != "number" {
			m.fail("TypeError", "Number.prototype."+k+" requires that 'this' be a Number.")
		}
		return m.numberMethod(k, self, args), true
	}
	return value{}, false
}
