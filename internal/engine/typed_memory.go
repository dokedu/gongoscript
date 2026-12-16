package engine

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

const typedLimit = 10_000_000

// Only ArrayBuffer owns Bytes. Views refer to it by heap identity, so aliases
// survive suspending and restoring the VM without serializing duplicate slices.
type typedData struct {
	Buffer                    value
	Bytes, Pending            []byte
	Offset, Length, Width     int
	Fatal, IgnoreBOM, Started bool
}

var typedKinds = strings.Fields("Int8 Uint8 Int16 Uint16 Int32 Uint32 Float16 Float32 Float64 BigInt64 BigUint64 Uint8Clamped")

func typedWidth(class string) int {
	switch strings.TrimSuffix(class, "Array") {
	case "Buffer", "Int8", "Uint8", "Uint8Clamped":
		return 1
	case "Int16", "Uint16", "Float16":
		return 2
	case "Int32", "Uint32", "Float32":
		return 4
	case "Float64", "BigInt64", "BigUint64":
		return 8
	}
	return 0
}
func (m *machine) typedLength(v value) (int, bool) {
	if d := m.Heap[v.R].Typed; d != nil && d.Width > 0 {
		return d.Length / d.Width, true
	}
	return 0, false
}
func (m *machine) typedBytes(v value) []byte {
	d := m.Heap[v.R].Typed
	if d.Buffer.R == 0 {
		return d.Bytes
	}
	return m.Heap[d.Buffer.R].Typed.Bytes[d.Offset : d.Offset+d.Length]
}
func (m *machine) typedObject(class string, d *typedData) value {
	v := m.alloc("object")
	o := m.Heap[v.R]
	o.Class, o.Typed = class, d
	o.Proto = m.Heap[1].Props["\x00"+class]
	return v
}
func (m *machine) typedBuffer(n int) value {
	if n < 0 || n > 8*typedLimit {
		m.fail("RangeError", "Invalid array buffer length")
	}
	m.charge(n)
	return m.typedObject("ArrayBuffer", &typedData{Bytes: make([]byte, n), Length: n})
}
func (m *machine) typedView(class string, b value, offset, size int) value {
	return m.typedObject(class, &typedData{Buffer: b, Offset: offset, Length: size, Width: typedWidth(class)})
}
func (m *machine) typedAlloc(class string, n int) value {
	if n < 0 || n > typedLimit {
		m.fail("RangeError", "Invalid array length")
	}
	size := n * typedWidth(class)
	return m.typedView(class, m.typedBuffer(size), 0, size)
}
func (m *machine) typedCopy(class string, src []byte) value {
	v := m.typedAlloc(class, len(src)/typedWidth(class))
	copy(m.typedBytes(v), src)
	return v
}
func (m *machine) typedClone(v value, seen map[int]value) (value, bool) {
	o := m.Heap[v.R]
	d := o.Typed
	if d == nil {
		return value{}, false
	}
	if x, ok := seen[v.R]; ok {
		return x, true
	}
	var x value
	if o.Class == "ArrayBuffer" {
		x = m.typedBuffer(d.Length)
		copy(m.typedBytes(x), d.Bytes)
	} else if d.Buffer.R != 0 {
		b, _ := m.typedClone(d.Buffer, seen)
		class := o.Class
		if class == "Buffer" {
			class = "Uint8Array"
		}
		x = m.typedView(class, b, d.Offset, d.Length)
	} else {
		return value{}, false
	}
	seen[v.R] = x
	return x, true
}

// Round directly from binary64 to avoid double rounding near half-precision midpoints.
func typedHalf(x float64) uint64 {
	sign := math.Float64bits(x) >> 63 << 15
	x = math.Abs(x)
	switch {
	case math.IsNaN(x):
		return 0x7e00
	case x >= 65520:
		return sign | 0x7c00
	case x < 0x1p-14:
		return sign | uint64(math.RoundToEven(x*0x1p24))
	}
	f, e := math.Frexp(x)
	return sign | (uint64(e+13)<<10 + uint64(math.RoundToEven(f*2048)))
}
func typedUnhalf(u uint64) float64 {
	e, f := int(u>>10&31), float64(u&1023)
	var x float64
	switch e {
	case 0:
		x = math.Ldexp(f, -24)
	case 31:
		if f != 0 {
			return math.NaN()
		}
		x = math.Inf(1)
	default:
		x = math.Ldexp(1024+f, e-25)
	}
	if u&32768 != 0 {
		return -x
	}
	return x
}
func typedBits(data []byte, little bool) uint64 {
	var u uint64
	for i, b := range data {
		if little {
			u |= uint64(b) << (8 * i)
		} else {
			u = u<<8 | uint64(b)
		}
	}
	return u
}
func typedPut(data []byte, little bool, u uint64) {
	for i := range data {
		j := i
		if !little {
			j = len(data) - 1 - i
		}
		data[j] = byte(u)
		u >>= 8
	}
}
func (m *machine) typedRead(class string, data []byte, little bool) value {
	u := typedBits(data, little)
	switch strings.TrimSuffix(class, "Array") {
	case "Float16":
		return num(typedUnhalf(u))
	case "Float32":
		return num(float64(math.Float32frombits(uint32(u))))
	case "Float64":
		return num(math.Float64frombits(u))
	case "BigInt64":
		return m.bigValue(big.NewInt(int64(u)))
	case "BigUint64":
		return m.bigValue(new(big.Int).SetUint64(u))
	case "Int8", "Int16", "Int32", "Int":
		shift := 64 - 8*len(data)
		return num(float64(int64(u<<shift) >> shift))
	}
	return num(float64(u))
}
func (m *machine) typedInt(x value) int {
	f := m.numericFloat(x)
	if math.IsNaN(f) {
		return 0
	}
	return int(min(0x1p53, max(-0x1p53, f)))
}
func (m *machine) typedEncode(class string, x value) uint64 {
	if strings.HasPrefix(class, "Big") {
		x = m.numericPrimitive(x)
		if x.K == "number" {
			m.fail("TypeError", "Cannot convert a number to a BigInt.")
		}
		z := m.toBig(x, false)
		if z.Sign() < 0 {
			return -z.Uint64()
		}
		return z.Uint64()
	}
	f := m.numericFloat(x)
	switch strings.TrimSuffix(class, "Array") {
	case "Float16":
		return typedHalf(f)
	case "Float32":
		return uint64(math.Float32bits(float32(f)))
	case "Float64":
		return math.Float64bits(f)
	case "Uint8Clamped":
		return uint64(math.RoundToEven(min(255, max(0, f))))
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return uint64(int64(math.Mod(f, 0x1p32)))
}
func (m *machine) typedAt(v value, i int) value {
	o := m.Heap[v.R]
	w := o.Typed.Width
	return m.typedRead(o.Class, m.typedBytes(v)[i*w:(i+1)*w], true)
}
func (m *machine) typedStore(v value, i int, x value) {
	o := m.Heap[v.R]
	w := o.Typed.Width
	bits := m.typedEncode(o.Class, x)
	if i >= 0 && i < o.Typed.Length/w {
		typedPut(m.typedBytes(v)[i*w:(i+1)*w], true, bits)
	}
}

// Materialize iterables before allocating the destination. Ordinary arrays
// can be indexed directly unless their iterator or its next method changed.
func (m *machine) typedSource(src value) value {
	if m.Heap[src.R].Typed != nil {
		return src
	}
	iter := m.boundaryRead(src, "Symbol.iterator")
	if iter.nullish() {
		return src
	}
	if src.K == "array" && iter == native("array.values") && m.Heap[m.Heap[1].Props["__iterProtoArray"].R].Props["next"] == native("iterator.next") {
		return src
	}
	return m.boundaryCall(m.Heap[1].Props["__typedCollect"], value{}, src, iter)
}

func (m *machine) typedFrom(class string, src value) value {
	if n, ok := m.typedLength(src); ok {
		o := m.Heap[src.R]
		if strings.HasPrefix(o.Class, "Big") != strings.HasPrefix(class, "Big") {
			m.fail("TypeError", "Cannot mix BigInt and other types, use explicit conversions")
		}
		if class == o.Class || class == "Buffer" && o.Typed.Width == 1 {
			return m.typedCopy(class, m.typedBytes(src))
		}
		a := m.typedAlloc(class, n)
		for i := range n {
			m.typedStore(a, i, m.typedAt(src, i))
		}
		return a
	}
	n := max(0, m.typedInt(m.boundaryRead(src, "length")))
	a := m.typedAlloc(class, n)
	for i := range n {
		m.typedStore(a, i, m.boundaryRead(src, strconv.Itoa(i)))
	}
	return a
}
func (m *machine) typedNew(class string, args []value) value {
	a, b, c := arg(args, 0), arg(args, 1), arg(args, 2)
	switch class {
	case "TextEncoder", "TextDecoder":
		return m.typedCodecNew(class, a, b)
	case "ArrayBuffer":
		return m.typedBuffer(m.typedInt(a))
	case "Buffer":
		if a.K == "number" {
			return m.bufferStatic("alloc", args)
		}
		return m.bufferStatic("from", args)
	}
	if m.Heap[a.R].Class == "ArrayBuffer" && m.Heap[a.R].Typed != nil {
		return m.typedBufferView(class, a, b, c)
	}
	if class == "DataView" {
		m.fail("TypeError", "First argument to DataView constructor must be an ArrayBuffer")
	}
	if a.K == "generator" || a.K == "object" || a.K == "array" || a.K == "closure" || a.K == "native" {
		return m.typedFrom(class, m.typedSource(a))
	}
	n := m.typedInt(a)
	if n < 0 || n > typedLimit {
		m.fail("RangeError", "Invalid typed array length: "+a.text())
	}
	return m.typedAlloc(class, n)
}
func (m *machine) typedBufferView(class string, a, b, c value) value {
	off := m.typedInt(b)
	size := len(m.typedBytes(a))
	width := max(1, typedWidth(class))
	if off < 0 || off > size {
		m.fail("RangeError", "Start offset "+b.text()+" is outside the bounds of the buffer")
	}
	if off%width != 0 {
		m.fail("RangeError", "start offset of "+class+" should be a multiple of "+strconv.Itoa(width))
	}
	size -= off
	if c.K != "" {
		n := m.typedInt(c)
		if n < 0 || n > size/width {
			if class == "DataView" {
				m.fail("RangeError", "Invalid DataView length "+c.text())
			}
			m.fail("RangeError", "Invalid typed array length: "+c.text())
		}
		size = n * width
	} else if size%width != 0 {
		m.fail("RangeError", "byte length of "+class+" should be a multiple of "+strconv.Itoa(width))
	}
	if class != "DataView" && size/width > typedLimit {
		m.fail("RangeError", "Invalid array length")
	}
	return m.typedView(class, a, off, size)
}
func (m *machine) typedDataView(method string, v value, args []value) value {
	class := method[3:]
	width := typedWidth(class)
	offset := m.typedInt(arg(args, 0))
	data := m.typedBytes(v)
	const msg = "Offset is outside the bounds of the DataView"
	if offset < 0 || offset >= 1<<53 {
		m.fail("RangeError", msg)
	}
	write := strings.HasPrefix(method, "set")
	var bits uint64
	if write {
		bits = m.typedEncode(class, arg(args, 1))
	}
	if offset > len(data)-width {
		m.fail("RangeError", msg)
	}
	data = data[offset : offset+width]
	if !write {
		return m.typedRead(class, data, arg(args, 1).truth())
	}
	typedPut(data, arg(args, 2).truth(), bits)
	return value{}
}
