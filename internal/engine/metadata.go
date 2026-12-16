package engine

import (
	"math"
	"math/bits"
	"math/rand/v2"
	"slices"
	"strings"
)

// Define built-ins in their public enumeration order. The prelude replaces
// forward declarations with its closures without changing their positions.
func metadataOrder(o *object, fields string) {
	keys := strings.Fields(fields)
	for _, k := range keys {
		if _, ok := o.Props[k]; !ok {
			o.hidden(k, value{})
		}
		o.Hidden[k] = true
	}
	for _, k := range o.Keys {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	o.Keys = keys
}

func (m *machine) initMetadata(root *object) {
	ctor := func(name string) *object { return m.Heap[root.Props[name].R] }
	proto := func(name string) *object { return m.Heap[m.builtinPrototype(name).R] }
	metadataOrder(proto("Object"), "constructor hasOwnProperty isPrototypeOf propertyIsEnumerable toString toLocaleString valueOf")
	if root.Props["Function"].R != 0 {
		// Undefined slots leave a function's computed length and name visible
		// through normal property lookup, including after an own field is deleted.
		p := proto("Function")
		metadataOrder(p, "length name toString call apply bind caller arguments constructor")
		for _, k := range []string{"caller", "arguments"} {
			m.accessor(m.builtinPrototype("Function"), k, native("metadata.restricted"), "get", true)
			m.accessor(m.builtinPrototype("Function"), k, native("metadata.restricted"), "set", true)
		}
	}
	for _, k := range []string{"toString", "valueOf"} {
		proto("Boolean").hidden(k, native("Boolean."+k))
	}
	metadataOrder(ctor("Number"), "length name prototype MAX_SAFE_INTEGER MIN_SAFE_INTEGER MAX_VALUE MIN_VALUE EPSILON NaN POSITIVE_INFINITY NEGATIVE_INFINITY isInteger isFinite isNaN isSafeInteger parseInt parseFloat")
	metadataOrder(proto("Number"), "constructor toFixed toLocaleString toExponential toPrecision toString valueOf")
	for _, k := range []string{"resolve", "reject", "withResolvers"} {
		ctor("Promise").hidden(k, native("Promise."+k))
	}
	metadataOrder(ctor("Promise"), "length name prototype all allSettled race any resolve reject withResolvers try")
	metadataOrder(proto("Promise"), "constructor then catch finally")
	for _, name := range strings.Fields("Error TypeError RangeError SyntaxError ReferenceError EvalError URIError AggregateError") {
		p := proto(name)
		p.hidden("name", str(name))
		p.hidden("message", str(""))
		if name == "Error" {
			p.hidden("toString", native("Object.toString"))
		} else {
			p.Proto = m.builtinPrototype("Error")
			ctor(name).Proto = root.Props["Error"]
		}
		metadataOrder(p, "name message constructor")
	}
	console := ctor("console")
	for _, k := range []string{"dirxml", "clear"} {
		delete(console.Props, k)
		if i := slices.Index(console.Keys, k); i >= 0 {
			console.Keys = slices.Delete(console.Keys, i, i+1)
		}
	}
	metadataOrder(console, "log info debug warn error dir table assert count countReset group groupCollapsed groupEnd trace time timeLog timeEnd")
	o := ctor("Math")
	o.Const = map[string]bool{}
	o.Fixed = map[string]bool{}
	for _, c := range []struct {
		k string
		x float64
	}{
		{"PI", math.Pi}, {"E", math.E}, {"LN2", math.Ln2}, {"LN10", math.Ln10}, {"LOG2E", math.Log2E}, {"LOG10E", math.Log10E}, {"SQRT2", math.Sqrt2}, {"SQRT1_2", math.Sqrt2 / 2},
	} {
		o.hidden(c.k, num(c.x))
		o.Const[c.k] = true
		o.Fixed[c.k] = true
	}
	methods := "random max min hypot abs acos acosh asin asinh atan atan2 atanh floor ceil round trunc sign sqrt cbrt pow cos cosh sin sinh tan tanh log log2 log10 log1p exp expm1 f16round fround clz32 imul sumPrecise"
	for _, k := range strings.Fields(methods) {
		o.hidden(k, native("Math."+k))
	}
	metadataOrder(o, "PI E LN2 LN10 LOG2E LOG10E SQRT2 SQRT1_2 "+methods)
	o.hidden("Symbol.toStringTag", str("Math"))
}

func metadataSymbolKey(k string) bool {
	switch k {
	case "Symbol.iterator", "Symbol.asyncIterator", "Symbol.toPrimitive", "Symbol.toStringTag":
		return true
	}
	return false
}

// Restrict module access to the data-only facades backed by VM globals.
func (m *machine) metadataModule(name string, spec value) (value, bool) {
	if !m.Options.StandardGlobals || spec.K != "string" {
		return value{}, false
	}
	id := strings.TrimPrefix(spec.S, "node:")
	exports := ""
	switch id {
	case "buffer":
		exports = "Buffer atob btoa"
	case "url":
		exports = "URL URLSearchParams"
	case "util":
		exports = "TextEncoder TextDecoder"
	default:
		return value{}, false
	}
	root := m.Heap[1]
	key := "\x00module:" + id
	mod := root.Props[key]
	if mod.R == 0 {
		mod = m.alloc("object")
		for _, k := range strings.Fields(exports) {
			m.Heap[mod.R].put(k, root.Props[k])
		}
		root.put(key, mod)
	}
	if name == "import" {
		p := m.alloc("promise")
		m.settle(p.R, mod, false)
		return p, true
	}
	return mod, true
}

var metadataUnaryMath = map[string]func(float64) float64{
	"acos": math.Acos, "acosh": math.Acosh, "asin": math.Asin, "asinh": math.Asinh, "atan": math.Atan, "atanh": math.Atanh,
	"cbrt": math.Cbrt, "cos": math.Cos, "cosh": math.Cosh, "sin": math.Sin, "sinh": math.Sinh, "tan": math.Tan, "tanh": math.Tanh,
	"log": math.Log, "log2": math.Log2, "log10": math.Log10, "log1p": math.Log1p, "exp": math.Exp, "expm1": math.Expm1,
}

func (m *machine) metadataMath(k string, args []value) (value, bool) {
	a, b := arg(args, 0), arg(args, 1)
	if f := metadataUnaryMath[k]; f != nil {
		return num(f(m.numericFloat(a))), true
	}
	uint32arg := func(x value) uint32 { return uint32(int64(math.Mod(m.numericFloat(x), 1<<32))) }
	switch k {
	case "random":
		if m.Workflow != nil {
			return num(m.Workflow.random()), true
		}
		return num(rand.Float64()), true
	case "atan2":
		return num(math.Atan2(m.numericFloat(a), m.numericFloat(b))), true
	case "clz32":
		return num(float64(bits.LeadingZeros32(uint32arg(a)))), true
	case "imul":
		return num(float64(int32(uint32arg(a) * uint32arg(b)))), true
	}
	return value{}, false
}
