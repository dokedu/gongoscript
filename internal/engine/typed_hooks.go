package engine

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
)

const typedCallbacks = "map filter forEach some every find findIndex findLast findLastIndex reduce reduceRight sort toSorted"

func (m *machine) typedConstructor(name string) bool {
	switch name {
	case "Buffer", "ArrayBuffer", "DataView", "TextEncoder", "TextDecoder":
		return true
	}
	return strings.HasSuffix(name, "Array") && typedWidth(name) != 0
}

func (m *machine) initTyped(root *object) {
	for _, kind := range typedKinds {
		m.typedDefine(root, kind+"Array")
	}
	for _, name := range []string{"Buffer", "ArrayBuffer", "DataView", "TextEncoder", "TextDecoder"} {
		m.typedDefine(root, name)
	}
	for _, name := range strings.Fields("atob btoa __typedInstall __typedInput __typedMake __typedCheck __typedDefaultSort") {
		root.put(name, native(name))
	}
}
func (m *machine) typedDefine(root *object, class string) {
	ctor := native(class)
	ctor.R = m.alloc("object").R
	proto := m.alloc("object")
	c, p := m.Heap[ctor.R], m.Heap[proto.R]
	root.put(class, ctor)
	// Keep intrinsic prototypes independent of reassignment of the globals.
	root.put("\x00"+class, proto)
	c.Hidden = map[string]bool{}
	p.Hidden = map[string]bool{}

	length := 3
	static, methods := "from of", "BYTES_PER_ELEMENT length byteLength byteOffset buffer at slice subarray set fill reverse sort toSorted toReversed with copyWithin indexOf lastIndexOf includes join toString"
	switch class {
	case "ArrayBuffer":
		length = 1
		static = "isView"
		methods = "byteLength slice"
	case "DataView":
		length = 1
		static = ""
		methods = "buffer byteLength byteOffset"
		for _, kind := range typedKinds {
			if kind != "Uint8Clamped" {
				methods += " get" + kind + " set" + kind
			}
		}
	case "TextEncoder":
		length = 0
		static = ""
		methods = "encoding encode encodeInto constructor"
	case "TextDecoder":
		length = 0
		static = ""
		methods = "encoding fatal ignoreBOM decode constructor"
	case "Buffer":
		c.Proto = root.Props["Uint8Array"]
		p.Proto = root.Props["\x00Uint8Array"]
		static = "of copyBytesFrom from alloc allocUnsafe allocUnsafeSlow byteLength concat isBuffer isEncoding compare poolSize"
		methods = "toString toJSON slice subarray equals compare indexOf lastIndexOf includes write fill copy"
		for _, op := range []string{"read", "write"} {
			for _, kind := range strings.Fields("UInt8 Uint8 Int8 UInt16LE Uint16LE UInt16BE Uint16BE Int16LE Int16BE UInt32LE Uint32LE UInt32BE Uint32BE Int32LE Int32BE FloatLE FloatBE DoubleLE DoubleBE UIntLE UintLE UIntBE UintBE IntLE IntBE BigInt64LE BigInt64BE BigUInt64LE BigUint64LE BigUInt64BE BigUint64BE") {
				methods += " " + op + kind
			}
		}
		methods += " swap16 swap32 swap64"
	default:
		if class == "Uint8Array" {
			static += " fromBase64 fromHex"
			methods += " toBase64 toHex setFromBase64 setFromHex"
		}
		static += " BYTES_PER_ELEMENT"
		methods += " keys values entries " + strings.TrimSuffix(typedCallbacks, " sort toSorted") + " Symbol.iterator"
	}
	c.put("length", num(float64(length)))
	c.put("name", str(class))
	c.put("prototype", proto)
	if !strings.HasPrefix(class, "Text") {
		methods = "constructor " + methods
	}
	for _, k := range strings.Fields(static) {
		switch k {
		case "BYTES_PER_ELEMENT":
			c.put(k, num(float64(typedWidth(class))))
		case "poolSize":
			c.put(k, num(8192))
		default:
			c.put(k, native("typed."+class+"."+k))
		}
	}
	for _, k := range strings.Fields(methods) {
		switch k {
		case "constructor":
			p.put(k, ctor)
		case "BYTES_PER_ELEMENT":
			p.put(k, num(float64(typedWidth(class))))
		case "Symbol.iterator":
			p.put(k, p.Props["values"])
		case "buffer", "byteLength", "byteOffset", "length", "encoding", "fatal", "ignoreBOM":
			m.accessor(proto, k, native("typed."+class+".get."+k), "get", true)
		default:
			p.put(k, native("typed."+class+".prototype."+k))
		}
	}
	for _, o := range []*object{c, p} {
		for _, k := range o.Keys {
			o.Hidden[k] = true
		}
	}
}

func (m *machine) typedDescribe(v value) string {
	switch v.K {
	case "", "null":
		return v.text()
	case "array":
		return "an array"
	case "object":
		class := m.Heap[v.R].Class
		if class == "" || strings.HasPrefix(class, "Text") {
			return "a data object"
		}
		if strings.HasPrefix(class, "I") || strings.HasPrefix(class, "A") {
			return "an " + class
		}
		return "a " + class
	case "closure", "native":
		return "a function"
	}
	return "a " + v.K
}
func (m *machine) typedIncompatible(class, method string, v value) {
	m.fail("TypeError", class+".prototype."+method+" called on incompatible receiver "+m.typedDescribe(v)+".")
}
func (m *machine) typedGetter(class, k string, v value) value {
	o := m.Heap[v.R]
	d := o.Typed
	if class == "TextEncoder" && k == "encoding" {
		return str("utf-8")
	}
	if d == nil || o.Class != class && !(typedWidth(class) > 0 && d.Width > 0) {
		m.typedIncompatible(class, k, v)
	}
	switch k {
	case "length":
		return num(float64(d.Length / d.Width))
	case "byteLength":
		return num(float64(d.Length))
	case "byteOffset":
		return num(float64(d.Offset))
	case "buffer":
		return d.Buffer
	case "encoding":
		return str("utf-8")
	case "fatal":
		return boolean(d.Fatal)
	case "ignoreBOM":
		return boolean(d.IgnoreBOM)
	}
	return value{}
}
func typedArity(name string) int {
	switch name {
	case "of", "keys", "values", "entries", "reverse", "toReversed", "toString", "toJSON", "toHex", "toBase64", "encode", "decode":
		return 0
	case "copyBytesFrom":
		return 3
	case "encodeInto", "slice", "subarray", "with", "copyWithin", "compare", "concat":
		return 2
	}
	if strings.HasPrefix(name, "write") || strings.HasPrefix(name, "set") && typedWidth(name[3:]) != 0 {
		return 2
	}
	return 1
}
func (m *machine) typedGet(v value, k string) (value, bool) {
	o := m.Heap[v.R]
	if v.K == "native" {
		if strings.HasPrefix(v.S, "typed.") {
			method := v.S[strings.LastIndexByte(v.S, '.')+1:]
			if k == "name" {
				return str(method), true
			}
			if k == "length" {
				return num(float64(typedArity(method))), true
			}
		}
		if v.S == "Buffer" && o.Proto.R != 0 {
			if x, ok := m.Heap[o.Proto.R].Props[k]; ok {
				return x, true
			}
		}
	}
	if v.K != "object" {
		return value{}, false
	}
	if d := o.Typed; d != nil {
		if d.Width > 0 {
			if i, ok := arrayIndex(k); ok {
				if i < d.Length/d.Width {
					return m.typedAt(v, i), true
				}
				return value{}, true
			}
			if k == "toLocaleString" {
				return native("typed." + o.Class + ".prototype.join"), true
			}
		}
		if k == "Symbol.toStringTag" {
			if o.Class == "Buffer" {
				return str("Uint8Array"), true
			}
			return str(o.Class), true
		}
		for p, i := o.Proto, 0; p.R != 0 && i < 2; i++ {
			po := m.Heap[p.R]
			if fn := po.Getters[k]; strings.HasPrefix(fn.S, "typed.") {
				return m.typedGetter(o.Class, k, v), true
			}
			if x, ok := po.Props[k]; ok {
				return x, true
			}
			p = po.Proto
		}
	}
	if fn := o.Getters[k]; strings.HasPrefix(fn.S, "typed.") {
		return m.typedGetter(strings.Split(fn.S, ".")[1], k, v), true
	}
	return value{}, false
}
func (m *machine) typedSet(v value, k string, x value) bool {
	o := m.Heap[v.R]
	d := o.Typed
	if d == nil {
		return false
	}
	if d.Width != 0 {
		if i, ok := arrayIndex(k); ok {
			m.typedStore(v, i, x)
			return true
		}
		if k == "-0" || k == "NaN" || k == "Infinity" || k == "-Infinity" {
			return true
		}
		if len(k) > 0 && (k[0] == '-' || k[0] >= '0' && k[0] <= '9') {
			if n, err := strconv.ParseFloat(k, 64); err == nil && num(n).text() == k {
				return true
			}
		}
	}
	for p, i := o.Proto, 0; p.R != 0 && i < 2; i++ {
		if _, ok := m.Heap[p.R].Getters[k]; ok {
			m.fail("TypeError", "Cannot set property '"+k+"' of "+m.typedDescribe(v)+" which has only a getter.")
		}
		p = m.Heap[p.R].Proto
	}
	return false
}
func (m *machine) typedBuiltin(name string, self value, args []value) (value, bool) {
	if m.typedConstructor(name) {
		if name != "Buffer" {
			pc := m.Tasks[0].frame().PC
			var ins instruction
			if pc > 0 {
				ins = m.instruction(pc - 1)
			}
			if ins.op != opNew && !(ins.op == opSpreadCall && ins.name == "new") {
				m.fail("TypeError", "Constructor "+name+" requires 'new'.")
			}
		}
		return m.typedNew(name, args), true
	}
	a := arg(args, 0)
	switch name {
	case "__typedInstall", "__typedInput", "__typedMake", "__typedCheck", "__typedDefaultSort":
		return m.typedHelper(name, args), true
	case "__spreadSize":
		if d := m.Heap[a.R].Typed; d != nil && d.Width == 0 && m.get(a, "Symbol.iterator").nullish() {
			m.fail("TypeError", "Spread requires a synchronous iterable.")
		}
	case "String":
		if s, ok := m.typedString(a); ok {
			return str(s), true
		}
	case "atob", "btoa":
		return m.typedBase64Global(name, args), true
	case "crypto.getRandomValues":
		if _, ok := m.typedLength(a); !ok {
			m.fail("TypeError", "crypto.getRandomValues expects a Uint8Array, received "+m.typedDescribe(a)+".")
		}
		if strings.HasPrefix(m.Heap[a.R].Class, "Float") {
			m.fail("TypeError", "crypto.getRandomValues expects an integer typed array, received "+m.typedDescribe(a)+".")
		}
		data := m.typedBytes(a)
		if len(data) > 65536 {
			m.fail("RangeError", "The requested length exceeds 65,536 bytes.")
		}
		if m.Workflow != nil {
			m.fail("TypeError", "Use an external request for cryptographic randomness in workflows.")
		}
		rand.Read(data)
		return a, true
	}
	if !strings.HasPrefix(name, "typed.") {
		return value{}, false
	}
	class, op, _ := strings.Cut(name[6:], ".")
	if k, ok := strings.CutPrefix(op, "get."); ok {
		return m.typedGetter(class, k, self), true
	}
	method, proto := strings.CutPrefix(op, "prototype.")
	if !proto {
		switch op {
		case "isView":
			d := m.Heap[a.R].Typed
			return boolean(d != nil && d.Buffer.R != 0), true
		case "of":
			return m.typedFrom(class, m.array(args)), true
		case "fromHex", "fromBase64":
			return m.typedFormat(op, self, args), true
		}
		if class == "Buffer" {
			return m.bufferStatic(op, args), true
		}
		return m.typedFrom(class, a), true
	}
	o := m.Heap[self.R]
	if o.Typed == nil || o.Class != class && !(typedWidth(class) > 0 && o.Typed.Width > 0) {
		m.typedIncompatible(class, method, self)
	}
	switch class {
	case "ArrayBuffer":
		i, j := m.typedBounds(args, o.Typed.Length)
		v := m.typedBuffer(j - i)
		copy(m.typedBytes(v), m.typedBytes(self)[i:j])
		return v, true
	case "DataView":
		return m.typedDataView(method, self, args), true
	case "TextEncoder", "TextDecoder":
		return m.typedCodec(method, self, args), true
	case "Buffer":
		if method == "slice" {
			method = "subarray"
		}
		if method != "subarray" && method != "join" {
			return m.bufferMethod(method, self, args), true
		}
	}
	switch method {
	case "setFromHex", "setFromBase64", "toHex", "toBase64":
		return m.typedFormat(method, self, args), true
	}
	return m.typedMethod(method, self, args), true
}

func (m *machine) typedExport(v value) (any, bool) {
	if !m.done {
		return m.typedHost(v)
	}
	if d := m.Heap[v.R].Typed; d != nil && (d.Buffer.R != 0 || m.Heap[v.R].Class == "ArrayBuffer") {
		panic(&Failure{"InvalidDataValue", "cannot export " + m.Heap[v.R].Class})
	}
	return nil, false
}
func (m *machine) typedHost(v value) (any, bool) {
	o := m.Heap[v.R]
	if o.Typed == nil || o.Typed.Buffer.R == 0 && o.Class != "ArrayBuffer" {
		return nil, false
	}
	data := m.typedBytes(v)
	m.charge(len(data) * 8)
	b := make([]int, len(data))
	for i, x := range data {
		b[i] = int(x)
	}
	return map[string]any{"$bytes": b, "$typed": o.Class}, true
}
func (m *machine) typedImport(x map[string]any) (value, bool) {
	class, _ := x["$typed"].(string)
	data, ok := x["$bytes"].([]any)
	if !ok || len(x) != 2 || !m.typedConstructor(class) || strings.HasPrefix(class, "Text") || len(data) > typedLimit || len(data)%max(1, typedWidth(class)) != 0 {
		return value{}, false
	}
	for _, item := range data {
		f, ok := item.(float64)
		if !ok || f != float64(byte(f)) {
			return value{}, false
		}
	}
	b := m.typedBuffer(len(data))
	dst := m.typedBytes(b)
	for i, item := range data {
		dst[i] = byte(item.(float64))
	}
	if class == "ArrayBuffer" {
		return b, true
	}
	return m.typedView(class, b, 0, len(data)), true
}
func (m *machine) typedString(v value) (string, bool) {
	o := m.Heap[v.R]
	if o.Typed == nil {
		return "", false
	}
	if o.Class == "Buffer" {
		return m.bufferMethod("toString", v, nil).S, true
	}
	if o.Typed.Width > 0 {
		return m.typedJoin(v, ",", false), true
	}
	return "[object " + o.Class + "]", true
}
func (m *machine) typedInspect(v value) (string, bool) {
	o := m.Heap[v.R]
	n, ok := m.typedLength(v)
	if !ok {
		return "", false
	}
	if o.Class == "Buffer" {
		var s strings.Builder
		s.WriteString("<Buffer")
		for _, b := range m.typedBytes(v)[:min(50, n)] {
			fmt.Fprintf(&s, " %02x", b)
		}
		if n > 50 {
			fmt.Fprintf(&s, " ... %d more byte", n-50)
			if n != 51 {
				s.WriteString("s")
			}
		}
		return s.String() + ">", true
	}
	return fmt.Sprintf("%s(%d) [%s]", o.Class, n, m.typedJoin(v, ",", true)), true
}
