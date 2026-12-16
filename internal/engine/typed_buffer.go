package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

func (m *machine) bufferError(kind, code, msg string) {
	v := m.exception(kind, msg, "ExecutionFailure")
	if code != "" {
		m.Heap[v.R].put("code", str(code))
	}
	panic(thrown{v})
}
func (m *machine) bufferType(argName, expected string, x value) {
	got := x.text()
	switch x.K {
	case "number", "boolean":
		got = "type " + x.K + " (" + x.text() + ")"
	case "string":
		s := x.S
		if len(s) > 28 {
			s = s[:25] + "..."
		}
		got = "type string ('" + s + "')"
	case "bigint":
		got = "type bigint (" + x.S + "n)"
	case "object", "array":
		got = m.typedDescribe(x)
	}
	m.bufferError("TypeError", "ERR_INVALID_ARG_TYPE", fmt.Sprintf(`The "%s" argument must be of type %s. Received %s`, argName, expected, got))
}
func (m *machine) bufferRange(key, required string, x value) {
	got := x.text()
	if (x.K == "bigint" && len(strings.TrimPrefix(got, "-")) > 10) || (x.K == "number" && math.Abs(x.N) > 1<<32 && !math.IsInf(x.N, 0)) {
		sign := ""
		if strings.HasPrefix(got, "-") {
			sign = "-"
			got = got[1:]
		}
		var grouped strings.Builder
		grouped.WriteString(sign)
		for i, c := range got {
			if i != 0 && (len(got)-i)%3 == 0 {
				grouped.WriteByte('_')
			}
			grouped.WriteRune(c)
		}
		got = grouped.String()
	}
	if x.K == "bigint" {
		got += "n"
	}
	m.bufferError("RangeError", "ERR_OUT_OF_RANGE", fmt.Sprintf(`The value of "%s" is out of range. It must be %s. Received %s`, key, required, got))
}
func (m *machine) bufferIndex(key string, x value, def, lo, hi int) int {
	if x.K == "" && def >= 0 {
		x = num(float64(def))
	}
	if x.K == "object" || x.K == "array" {
		x = num(x.number())
	}
	if x.K != "number" {
		m.bufferType(key, "number", x)
	}
	if math.Trunc(x.N) != x.N {
		m.bufferRange(key, "an integer", x)
	}
	if hi < lo {
		m.bufferError("RangeError", "ERR_BUFFER_OUT_OF_BOUNDS", "Attempt to access memory outside buffer bounds")
	}
	if x.N < float64(lo) || x.N > float64(hi) {
		op := "and"
		if hi == 1<<53-1 {
			op = "&&"
		}
		m.bufferRange(key, fmt.Sprintf(">= %d %s <= %d", lo, op, hi), x)
	}
	return int(x.N)
}
func (m *machine) bufferSize(x value) int {
	if x.K != "number" {
		m.bufferType("size", "number", x)
	}
	if x.N < 0 || x.N > typedLimit || math.IsNaN(x.N) {
		m.bufferError("RangeError", "ERR_OUT_OF_RANGE", "The argument 'size' is invalid. Received "+x.text())
	}
	return int(x.N)
}
func bufferEncoding(name string) string {
	switch strings.ToLower(name) {
	case "utf8", "utf-8":
		return "utf8"
	case "ucs2", "ucs-2", "utf16le", "utf-16le":
		return "utf16le"
	case "latin1", "binary":
		return "latin1"
	case "ascii", "hex", "base64", "base64url":
		return strings.ToLower(name)
	}
	return ""
}
func (m *machine) bufferEncoding(v value) string {
	if v.K != "string" || v.S == "" {
		return "utf8"
	}
	enc := bufferEncoding(v.S)
	if enc == "" {
		m.bufferError("TypeError", "ERR_UNKNOWN_ENCODING", "Unknown encoding: "+v.S)
	}
	return enc
}
func bufferTextSize(s, enc string) int {
	switch enc {
	case "hex":
		return len(s) / 2
	case "base64", "base64url":
		return len(strings.TrimRight(s, "=")) * 3 / 4
	case "utf16le", "latin1", "ascii":
		n := 0
		if utf8.ValidString(s) {
			for _, c := range s {
				n++
				if c > 65535 {
					n++
				}
			}
		} else {
			n = len(jsstring.Encode(s))
		}
		if enc == "utf16le" {
			return n * 2
		}
		return n
	}
	return len(jsstring.WellFormed(s))
}
func (m *machine) bufferEncode(s, enc string) []byte {
	n := bufferTextSize(s, enc)
	if n > typedLimit {
		m.fail("RangeError", "Invalid array length")
	}
	m.charge(n)
	switch enc {
	case "hex":
		data, _ := hex.DecodeString(s)
		return data
	case "base64", "base64url":
		data := make([]byte, n)
		var acc uint32
		bits, pos := 0, 0
		for _, c := range s {
			var v rune
			switch {
			case c == '=':
				return data[:pos]
			case c >= 'A' && c <= 'Z':
				v = c - 'A'
			case c >= 'a' && c <= 'z':
				v = c - 'a' + 26
			case c >= '0' && c <= '9':
				v = c - '0' + 52
			case c == '+' || c == '-':
				v = 62
			case c == '/' || c == '_':
				v = 63
			default:
				continue
			}
			acc = acc<<6 | uint32(v)
			bits += 6
			if bits >= 8 {
				bits -= 8
				data[pos] = byte(acc >> bits)
				pos++
			}
		}
		return data[:pos]
	case "utf16le", "latin1", "ascii":
		data := make([]byte, n)
		for i, u := range jsstring.Encode(s) {
			if enc == "utf16le" {
				data[i*2], data[i*2+1] = byte(u), byte(u>>8)
			} else {
				data[i] = byte(u)
			}
		}
		return data
	}
	return []byte(jsstring.WellFormed(s))
}
func (m *machine) bufferDecode(data []byte, enc string) string {
	if enc == "utf8" {
		return m.typedDecodeUTF8(data, &typedData{IgnoreBOM: true}, false)
	}
	m.charge(2 * len(data))
	switch enc {
	case "hex":
		return hex.EncodeToString(data)
	case "base64":
		return base64.StdEncoding.EncodeToString(data)
	case "base64url":
		return base64.RawURLEncoding.EncodeToString(data)
	case "ascii":
		return typedLatin(data, 127)
	case "latin1":
		return typedLatin(data, 255)
	}
	u := make([]uint16, len(data)/2)
	for i := range u {
		u[i] = uint16(data[i*2]) | uint16(data[i*2+1])<<8
	}
	return jsstring.Decode(u)
}
func (m *machine) bufferRequire(key string, v value) []byte {
	if !m.typedIsByte(v) {
		m.fail("TypeError", fmt.Sprintf(`The "%s" argument must be an instance of Buffer or Uint8Array. Received %s`, key, m.typedDescribe(v)))
	}
	return m.typedBytes(v)
}
func (m *machine) bufferStatic(op string, args []value) value {
	a, b, c := arg(args, 0), arg(args, 1), arg(args, 2)
	o := m.Heap[a.R]
	switch op {
	case "alloc", "allocUnsafe", "allocUnsafeSlow":
		out := m.typedAlloc("Buffer", m.bufferSize(a))
		if op == "alloc" && b.K != "" {
			m.bufferMethod("fill", out, []value{b, num(0), value{}, c})
		}
		return out
	case "isBuffer":
		return boolean(o.Class == "Buffer" && o.Typed != nil)
	case "isEncoding":
		return boolean(a.K == "string" && bufferEncoding(a.S) != "")
	case "compare":
		return num(float64(bytes.Compare(m.bufferRequire("buf1", a), m.bufferRequire("buf2", b))))
	case "byteLength":
		if o.Typed != nil {
			return num(float64(o.Typed.Length))
		}
		if a.K != "string" {
			m.bufferType("string", "string", a)
		}
		return num(float64(bufferTextSize(a.S, bufferEncoding(b.S))))
	case "from":
		if a.K == "string" {
			return m.typedCopy("Buffer", m.bufferEncode(a.S, m.bufferEncoding(b)))
		}
		if o.Class == "ArrayBuffer" && o.Typed != nil {
			return m.typedBufferView("Buffer", a, b, c)
		}
		if o.Props["type"] == str("Buffer") && o.Props["data"].K == "array" {
			a = o.Props["data"]
		}
		if a.K == "array" || o.Typed != nil || a.K == "object" && m.has(a, "length") {
			return m.typedFrom("Buffer", a)
		}
		m.bufferError("TypeError", "ERR_INVALID_ARG_TYPE", "The first argument must be of type string or an instance of Buffer, Uint8Array, or Array or an Array-like Object. Received "+m.typedDescribe(a))
	case "copyBytesFrom":
		n, ok := m.typedLength(a)
		if !ok {
			m.bufferError("TypeError", "ERR_INVALID_ARG_TYPE", `The "view" argument must be an instance of TypedArray. Received `+m.typedDescribe(a))
		}
		if n == 0 {
			return m.typedAlloc("Buffer", 0)
		}
		off := m.bufferIndex("offset", b, 0, 0, 1<<53-1)
		if off >= n {
			return m.typedAlloc("Buffer", 0)
		}
		count := min(n-off, m.bufferIndex("length", c, n-off, 0, 1<<53-1))
		w := o.Typed.Width
		return m.typedCopy("Buffer", m.typedBytes(a)[off*w:(off+count)*w])
	case "concat":
		if a.K != "array" {
			m.bufferType("list", "Array", a)
		}
		n := o.arrayLen()
		if n > typedLimit {
			m.fail("RangeError", "Invalid array length")
		}
		size := 0
		if b.K != "" {
			size = m.bufferSize(b)
		} else {
			for i := range n {
				size += len(m.bufferRequire("list["+strconv.Itoa(i)+"]", o.arrayValue(i)))
				if size > typedLimit {
					m.fail("RangeError", "Invalid array length")
				}
			}
		}
		v := m.typedAlloc("Buffer", size)
		dst := m.typedBytes(v)
		for i := range n {
			if len(dst) == 0 {
				break
			}
			dst = dst[copy(dst, m.bufferRequire("list["+strconv.Itoa(i)+"]", o.arrayValue(i))):]
		}
		return v
	}
	return value{}
}
func (m *machine) bufferPattern(x, enc value) []byte {
	switch x.K {
	case "string":
		return m.bufferEncode(x.S, m.bufferEncoding(enc))
	case "object":
		if m.typedIsByte(x) {
			return m.typedBytes(x)
		}
	}
	return []byte{byte(m.typedEncode("Buffer", x))}
}
func (m *machine) bufferSlice(data []byte, start, end value) []byte {
	i := min(len(data), max(0, m.typedInt(start)))
	j := len(data)
	if end.K != "" {
		j = min(j, max(i, m.typedInt(end)))
	}
	return data[i:j]
}
func (m *machine) bufferMethod(method string, v value, args []value) value {
	data := m.typedBytes(v)
	n := len(data)
	a, b, c, d := arg(args, 0), arg(args, 1), arg(args, 2), arg(args, 3)
	switch method {
	case "toJSON":
		out := m.alloc("object")
		arr := m.array(nil)
		m.charge(n * 48)
		items := make([]value, n)
		for i, x := range data {
			items[i] = num(float64(x))
		}
		m.Heap[arr.R].Items = items
		m.Heap[out.R].put("type", str("Buffer"))
		m.Heap[out.R].put("data", arr)
		return out
	case "toString":
		return str(m.bufferDecode(m.bufferSlice(data, b, c), m.bufferEncoding(a)))
	case "equals":
		return boolean(bytes.Equal(data, m.bufferRequire("otherBuffer", a)))
	case "compare":
		target := m.bufferSlice(m.bufferRequire("target", a), b, c)
		src := m.bufferSlice(data, d, arg(args, 4))
		return num(float64(bytes.Compare(src, target)))
	case "copy":
		target := m.bufferRequire("target", a)
		off := max(0, min(len(target), m.typedInt(b)))
		return num(float64(copy(target[off:], m.bufferSlice(data, c, d))))
	case "fill":
		if b.K == "string" {
			d = b
			b = value{}
			c = value{}
		} else if c.K == "string" {
			d = c
			c = value{}
		}
		dst := m.bufferSlice(data, b, c)
		pattern := m.bufferPattern(a, d)
		if len(pattern) == 0 {
			clear(dst)
		} else {
			for size := copy(dst, pattern); size < len(dst); {
				size += copy(dst[size:], dst[:size])
			}
		}
		return v
	case "write":
		if b.K == "string" {
			d = b
			b = value{}
			c = value{}
		} else if c.K == "string" {
			d = c
			c = value{}
		}
		off := m.bufferIndex("offset", b, 0, 0, n)
		size := m.bufferIndex("length", c, n-off, 0, n)
		enc := m.bufferEncoding(d)
		src := m.bufferEncode(m.stringify(a), enc)
		count := min(len(src), size, n-off)
		if enc == "utf8" {
			for count > 0 && count < len(src) && !utf8.RuneStart(src[count]) {
				count--
			}
		} else if enc == "utf16le" {
			count &^= 1
		}
		return num(float64(copy(data[off:], src[:count])))
	case "swap16", "swap32", "swap64":
		width, _ := strconv.Atoi(method[4:])
		width /= 8
		if n%width != 0 {
			m.bufferError("RangeError", "ERR_INVALID_BUFFER_SIZE", "Buffer size must be a multiple of "+method[4:]+"-bits")
		}
		for i := 0; i < n; i += width {
			for j := 0; j < width/2; j++ {
				p, q := i+j, i+width-j-1
				data[p], data[q] = data[q], data[p]
			}
		}
		return v
	case "indexOf", "lastIndexOf", "includes":
		if b.K == "string" {
			c = b
			b = value{}
		}
		pat := m.bufferPattern(a, c)
		off := m.typedInt(b)
		if off < 0 {
			off += n
		}
		index := -1
		if method == "lastIndexOf" {
			if b.K == "" || math.IsNaN(b.number()) {
				off = n
			}
			if off >= 0 {
				index = bytes.LastIndex(data[:min(n, off+len(pat))], pat)
			}
		} else {
			off = max(0, min(n, off))
			index = bytes.Index(data[off:], pat)
			if index >= 0 {
				index += off
			}
		}
		if method == "includes" {
			return boolean(index >= 0)
		}
		return num(float64(index))
	}
	return m.bufferNumeric(method, data, args)
}
func (m *machine) bufferNumeric(method string, data []byte, args []value) value {
	write := strings.HasPrefix(method, "write")
	x := arg(args, 0)
	if write && len(args) > 0 {
		args = args[1:]
	}
	kind := strings.TrimPrefix(strings.TrimPrefix(method, "write"), "read")
	little := strings.HasSuffix(kind, "LE")
	kind = strings.TrimSuffix(strings.TrimSuffix(kind, "LE"), "BE")
	kind = strings.Replace(kind, "UInt", "Uint", 1)
	switch kind {
	case "Float":
		kind = "Float32"
	case "Double":
		kind = "Float64"
	}
	width := typedWidth(kind)
	if width == 0 {
		width = m.bufferIndex("byteLength", arg(args, 1), -1, 1, 6)
	}
	var bits uint64
	if write {
		if x.K == "array" || x.K == "object" {
			x = num(m.numericFloat(x))
		}
		switch kind {
		case "BigInt64", "BigUint64":
			if x.K != "bigint" {
				m.bufferType("value", "bigint", x)
			}
			z := integer(x)
			if kind == "BigInt64" && !z.IsInt64() {
				m.bufferRange("value", ">= -(2n ** 63n) and < 2n ** 63n", x)
			}
			if kind == "BigUint64" && !z.IsUint64() {
				m.bufferRange("value", ">= 0n and < 2n ** 64n", x)
			}
			bits = m.typedEncode(kind, x)
		default:
			if x.K == "bigint" {
				m.fail("TypeError", "Conversion from 'BigInt' to 'number' is not allowed.")
			}
			if !strings.HasPrefix(kind, "Float") {
				limit := 1 << (width * 8)
				lo, hi := 0, limit-1
				if strings.HasPrefix(kind, "Int") {
					lo, hi = -limit/2, limit/2-1
				}
				f := m.numericFloat(x)
				if f < float64(lo) || f > float64(hi) {
					m.bufferRange("value", fmt.Sprintf(">= %d and <= %d", lo, hi), num(f))
				}
				if !math.IsNaN(f) {
					bits = uint64(int64(f))
				}
			} else {
				bits = m.typedEncode(kind, x)
			}
		}
	}
	off := m.bufferIndex("offset", arg(args, 0), 0, 0, len(data)-width)
	data = data[off : off+width]
	if !write {
		return m.typedRead(kind, data, little)
	}
	typedPut(data, little, bits)
	return num(float64(off + width))
}
