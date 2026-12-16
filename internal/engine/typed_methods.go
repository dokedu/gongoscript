package engine

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

func (m *machine) typedPosition(x value, n, def int) int {
	if x.K == "" {
		return def
	}
	i := m.typedInt(x)
	if i < 0 {
		i += n
	}
	return min(n, max(0, i))
}
func (m *machine) typedBounds(args []value, n int) (int, int) {
	i := m.typedPosition(arg(args, 0), n, 0)
	return i, max(i, m.typedPosition(arg(args, 1), n, n))
}
func (m *machine) typedJoin(v value, sep string, inspect bool) string {
	var s strings.Builder
	n, _ := m.typedLength(v)
	for i := range n {
		if i != 0 {
			m.charge(len(sep))
			s.WriteString(sep)
		}
		x := m.typedAt(v, i)
		t := x.text()
		m.charge(len(t))
		s.WriteString(t)
		if inspect && x.K == "bigint" {
			s.WriteByte('n')
		}
	}
	return s.String()
}
func (m *machine) typedCheck(fn value, method string) {
	switch fn.K {
	case "closure", "native", "bound":
		return
	}
	m.fail("TypeError", method+" expects a function callback.")
}

// Install the callback closures after the prelude declarations have executed.
func (m *machine) typedInstall() {
	root := m.Heap[1].Props
	for _, kind := range typedKinds {
		class := kind + "Array"
		ctor := m.Heap[root[class].R]
		proto := m.Heap[root["\x00"+class].R]
		for _, k := range strings.Fields(typedCallbacks + " from") {
			fn := root["__typed"+k]
			m.Heap[fn.R].Name = k
			if k == "from" {
				ctor.put(k, fn)
			} else {
				proto.put(k, fn)
			}
		}
	}
}
func (m *machine) typedHelper(name string, args []value) value {
	a, b, c := arg(args, 0), arg(args, 1), arg(args, 2)
	class := m.Heap[a.R].Class
	n, isArray := m.typedLength(a)
	isCtor := a.K == "native" && m.typedConstructor(a.S) && typedWidth(a.S) > 0
	if isCtor {
		class = a.S
	}
	switch name {
	case "__typedInstall":
		m.typedInstall()
	case "__typedInput":
		if !isCtor {
			m.fail("TypeError", "TypedArray.from called on incompatible receiver.")
		}
		if c.K != "" {
			m.typedCheck(c, class+".from")
		}
		if b.nullish() {
			m.fail("TypeError", class+".from expects a Uint8Array, an array, an iterable, or an array-like of numbers, received "+b.text()+".")
		}
		return m.typedSource(b)
	case "__typedMake":
		if !isCtor && !isArray {
			m.fail("TypeError", "Expected a typed array")
		}
		if c.truth() {
			return m.typedAlloc(class, max(0, m.typedInt(b)))
		}
		return m.typedFrom(class, b)
	case "__typedDefaultSort":
		if !isArray {
			m.typedIncompatible("%TypedArray%", b.S, a)
		}
		return m.typedSort(a, b.S == "toSorted")
	case "__typedCheck":
		if !isArray {
			m.typedIncompatible("%TypedArray%", b.S, a)
		}
		site := "TypedArray." + b.S
		if class == "Uint8Array" || class == "Buffer" {
			site = "Uint8Array." + b.S
		}
		if c.K != "" || b.S != "sort" && b.S != "toSorted" {
			m.typedCheck(c, site)
		}
		if n == 0 && (b.S == "reduce" || b.S == "reduceRight") && !arg(args, 3).truth() {
			m.fail("TypeError", site+" of an empty array with no initial value.")
		}
		return num(float64(n))
	}
	return value{}
}
func (m *machine) typedMethod(method string, v value, args []value) value {
	a, b := arg(args, 0), arg(args, 1)
	o := m.Heap[v.R]
	class, d := o.Class, o.Typed
	n, w := d.Length/d.Width, d.Width
	data := m.typedBytes(v)
	switch method {
	case "keys", "values", "entries":
		return m.newCollectionIterator(v, method)
	case "at":
		i := m.typedInt(a)
		if i < 0 {
			i += n
		}
		if i >= 0 && i < n {
			return m.typedAt(v, i)
		}
		return value{}
	case "join", "toString":
		sep := ","
		if method == "join" && a.K != "" {
			sep = m.stringify(m.numericCoerce(a, "string"))
		}
		return str(m.typedJoin(v, sep, false))
	case "slice", "subarray":
		i, j := m.typedBounds(args, n)
		if method == "subarray" {
			return m.typedView(class, d.Buffer, d.Offset+i*w, (j-i)*w)
		}
		return m.typedCopy(class, data[i*w:j*w])
	case "fill":
		bits := m.typedEncode(class, a)
		i, j := m.typedBounds(args[min(1, len(args)):], n)
		for ; i < j; i++ {
			typedPut(data[i*w:(i+1)*w], true, bits)
		}
		return v
	case "reverse", "toReversed":
		if method == "toReversed" {
			v = m.typedCopy(class, data)
			data = m.typedBytes(v)
		}
		for i := 0; i < n/2; i++ {
			for j := range w {
				x, y := i*w+j, (n-i-1)*w+j
				data[x], data[y] = data[y], data[x]
			}
		}
		return v
	case "with":
		i := m.typedInt(a)
		if i < 0 {
			i += n
		}
		bits := m.typedEncode(class, b)
		if i < 0 || i >= n {
			if class == "Uint8Array" || class == "Buffer" {
				m.fail("RangeError", "Uint8Array.with index is out of range.")
			}
			m.fail("RangeError", "Invalid typed array index")
		}
		out := m.typedCopy(class, data)
		typedPut(m.typedBytes(out)[i*w:(i+1)*w], true, bits)
		return out
	case "copyWithin":
		dst := m.typedPosition(a, n, 0)
		from, to := m.typedBounds(args[min(len(args), 1):], n)
		copy(data[dst*w:], data[from*w:to*w])
		return v
	case "set":
		off := m.typedInt(b)
		if a.nullish() {
			m.fail("TypeError", "Cannot convert undefined or null to object")
		}
		count := max(0, m.typedInt(m.boundaryRead(a, "length")))
		if off < 0 || count > n-off {
			m.fail("RangeError", class+".set: the source does not fit at that offset.")
		}
		if _, ok := m.typedLength(a); ok {
			if class == m.Heap[a.R].Class {
				copy(data[off*w:], m.typedBytes(a))
				return value{}
			}
			a = m.typedFrom(class, a)
			copy(data[off*w:], m.typedBytes(a))
			return value{}
		}
		for i := range count {
			m.typedStore(v, i+off, m.boundaryRead(a, strconv.Itoa(i)))
		}
		return value{}
	case "indexOf", "lastIndexOf", "includes":
		i, step := 0, 1
		if method == "lastIndexOf" {
			i, step = n-1, -1
			if len(args) > 1 {
				i = min(n-1, m.typedInt(b))
				if i < 0 {
					i += n
				}
			}
		} else {
			i = m.typedPosition(b, n, 0)
		}
		for ; i >= 0 && i < n; i += step {
			x := m.typedAt(v, i)
			if method == "includes" {
				if a == x || math.IsNaN(a.N) && math.IsNaN(x.N) {
					return boolean(true)
				}
			} else if a == x {
				return num(float64(i))
			}
		}
		if method == "includes" {
			return boolean(false)
		}
		return num(-1)
	}
	m.fail("TypeError", "Unsupported typed array method")
	return value{}
}
func (m *machine) typedSort(v value, copyFirst bool) value {
	class := m.Heap[v.R].Class
	n, _ := m.typedLength(v)
	m.charge(n * 48)
	a := make([]value, n)
	for i := range n {
		a[i] = m.typedAt(v, i)
	}
	slices.SortStableFunc(a, func(x, y value) int {
		if x.K == "bigint" {
			return integer(x).Cmp(integer(y))
		}
		if math.IsNaN(x.N) {
			if math.IsNaN(y.N) {
				return 0
			}
			return 1
		}
		if math.IsNaN(y.N) || x.N < y.N {
			return -1
		}
		if x.N > y.N {
			return 1
		}
		if x.N == 0 && math.Signbit(x.N) != math.Signbit(y.N) {
			if math.Signbit(x.N) {
				return -1
			}
			return 1
		}
		return 0
	})
	if copyFirst {
		v = m.typedAlloc(class, n)
	}
	for i, x := range a {
		m.typedStore(v, i, x)
	}
	return v
}
