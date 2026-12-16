package engine

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Dense storage covers a prefix; distant numeric properties live in Props.
// SparseLength is zero when Items describes the entire array.
const maxMaterializedArray = 1 << 24
const maxArrayLength = 1<<32 - 1

func (o *object) arrayLen() int { return max(len(o.Items), o.SparseLength) }
func (o *object) arraySlot(i int) value {
	if i < len(o.Items) {
		return o.Items[i]
	}
	if i < o.SparseLength {
		if x, ok := o.Props[strconv.Itoa(i)]; ok {
			return x
		}
	}
	return value{K: "hole"}
}
func (o *object) arrayValue(i int) value {
	x := o.arraySlot(i)
	if x.K == "hole" {
		return value{}
	}
	return x
}

func (m *machine) collectionsSet(v value, k string, x value) bool {
	if v.K != "array" {
		return false
	}
	o := m.Heap[v.R]
	if k == "length" {
		if o.Frozen {
			m.readOnlyArray(k)
		}
		f := x.number()
		if x.K == "bigint" {
			m.fail("TypeError", "Cannot convert a BigInt value to a number.")
		}
		if f < 0 || f > maxMaterializedArray || math.Trunc(f) != f {
			m.fail("RangeError", "Invalid array length")
		}
		m.resizeArray(o, int(f))
		return true
	}
	i, ok := arrayIndex(k)
	if !ok || i >= maxArrayLength {
		return false
	}
	m.writeArray(o, i, x)
	return true
}

func (m *machine) readOnlyArray(k string) {
	m.fail("TypeError", "Cannot assign to read only property '"+k+"'.")
}
func (m *machine) cannotExtendArray(i int) {
	m.fail("TypeError", "Cannot add property "+strconv.Itoa(i)+", object is not extensible.")
}
func (m *machine) cannotDeleteArray(i int) {
	m.fail("TypeError", "Cannot delete property '"+strconv.Itoa(i)+"'.")
}

func (m *machine) resizeArray(o *object, n int) {
	old := o.arrayLen()
	if n == old {
		return
	}
	if n < old && (o.Sealed || o.Frozen) {
		for _, k := range o.Keys {
			if i, ok := arrayIndex(k); ok && i >= n && i < old {
				m.cannotDeleteArray(i)
			}
		}
		for i := len(o.Items) - 1; i >= n; i-- {
			if o.Items[i].K != "hole" {
				m.cannotDeleteArray(i)
			}
		}
	}
	if n < len(o.Items) {
		clear(o.Items[n:])
		o.Items = o.Items[:n]
	}
	if o.SparseLength > n {
		o.Keys = slices.DeleteFunc(o.Keys, func(k string) bool {
			if i, ok := arrayIndex(k); ok && i >= n && i < maxArrayLength {
				delete(o.Props, k)
				return true
			}
			return false
		})
	}
	if n > len(o.Items) && n-len(o.Items) <= 65536 {
		start := len(o.Items)
		m.charge(64 * (n - start))
		o.Items = append(o.Items, make([]value, n-start)...)
		for i := start; i < n; i++ {
			o.Items[i].K = "hole"
		}
		if o.SparseLength != 0 {
			o.Keys = slices.DeleteFunc(o.Keys, func(k string) bool {
				if i, ok := arrayIndex(k); ok && i < n {
					o.Items[i] = o.Props[k]
					delete(o.Props, k)
					return true
				}
				return false
			})
		}
	}
	o.SparseLength = 0
	if n > len(o.Items) {
		o.SparseLength = n
	}
}

func (m *machine) writeArray(o *object, i int, x value) {
	if o.NonExtensible || o.Sealed || o.Frozen {
		present := o.arraySlot(i).K != "hole"
		if !present && x.K != "hole" {
			m.cannotExtendArray(i)
		}
		if present && x.K == "hole" && (o.Sealed || o.Frozen) {
			m.cannotDeleteArray(i)
		}
		if present && o.Frozen {
			m.readOnlyArray(strconv.Itoa(i))
		}
	}
	if i < len(o.Items) {
		o.Items[i] = x
		return
	}
	if i >= o.arrayLen() && x.K == "hole" {
		return
	}
	if o.SparseLength == 0 && i == len(o.Items) {
		m.charge(64)
		o.Items = append(o.Items, x)
		return
	}
	if o.SparseLength == 0 && i-len(o.Items) < 65536 {
		m.resizeArray(o, i+1)
		o.Items[i] = x
		return
	}
	k := strconv.Itoa(i)
	if x.K == "hole" {
		delete(o.Props, k)
		if j := slices.Index(o.Keys, k); j >= 0 {
			o.Keys = slices.Delete(o.Keys, j, j+1)
		}
		return
	}
	o.SparseLength = max(o.SparseLength, i+1)
	if _, ok := o.Props[k]; !ok {
		m.charge(128 + len(k))
	}
	o.put(k, x)
}

func (m *machine) arrayInteger(v value) int {
	if v.K == "symbol" {
		m.fail("TypeError", "Cannot convert a symbol to a number.")
	}
	if v.K == "bigint" {
		m.fail("TypeError", "Cannot convert a BigInt value to a number.")
	}
	f := v.number()
	if math.IsNaN(f) {
		return 0
	}
	return int(min(max(f, -1<<53), 1<<53))
}
func (m *machine) arrayPosition(v value, n, def int) int {
	if v.K == "" {
		return def
	}
	x := m.arrayInteger(v)
	if x < 0 {
		x += n
	}
	return min(n, max(0, x))
}
func (m *machine) has(v value, k string) bool {
	if m.Heap[v.R].Typed != nil {
		if i, ok := arrayIndex(k); ok {
			n, ok := m.typedLength(v)
			return ok && i < n
		}
	}
	o := m.Heap[v.R]
	if _, ok := o.Props[k]; ok {
		return true
	}
	if v.K == "array" {
		if k == "Symbol.iterator" {
			return true
		}
		if k == "length" {
			return true
		}
		if i, ok := arrayIndex(k); ok && i < len(o.Items) {
			return o.Items[i].K != "hole"
		}
	}
	if v.K == "string" {
		return k == "length" || m.get(v, k).K != ""
	}
	return false
}
func (m *machine) keys(v value) []string {
	o := m.Heap[v.R]
	m.charge(24 * (len(o.Keys) + len(o.Items)))
	keys := make([]string, 0, len(o.Keys)+len(o.Items))
	for i, x := range o.Items {
		if x.K != "hole" && !o.Hidden[strconv.Itoa(i)] {
			keys = append(keys, strconv.Itoa(i))
		}
	}
	for _, k := range o.Keys {
		if !o.Hidden[k] && !metadataSymbolKey(k) {
			keys = append(keys, k)
		}
	}
	if len(o.Keys) > 0 {
		slices.SortStableFunc(keys, func(a, b string) int {
			x, ok := arrayIndex(a)
			y, ok2 := arrayIndex(b)
			if !ok || x >= 4294967295 {
				x = 4294967295
			}
			if !ok2 || y >= 4294967295 {
				y = 4294967295
			}
			return cmp.Compare(x, y)
		})
	}
	return keys
}
func (m *machine) checkArrayMutation(o *object, n int, length bool) {
	old := o.arrayLen()
	if n > maxArrayLength {
		if n == maxArrayLength+1 {
			m.fail("RangeError", "Length exceeded the maximum array length")
		}
		m.fail("RangeError", "Invalid array length")
	}
	if n > old && (o.NonExtensible || o.Sealed || o.Frozen) {
		m.cannotExtendArray(old)
	}
	if n < old && (o.Sealed || o.Frozen) {
		m.cannotDeleteArray(old - 1)
	}
	if o.Frozen {
		if old > 0 {
			m.readOnlyArray("0")
		} else if length {
			m.readOnlyArray("length")
		}
	}
}
func (m *machine) checkArraySize(n int) {
	if n > maxMaterializedArray {
		m.fail("RangeError", "Invalid array length")
	}
}
func (m *machine) arrayCopy(o *object, start, end int, dense bool) value {
	n := max(0, end-start)
	m.checkArraySize(n)
	out := m.array(nil)
	m.charge(64 * n)
	a := make([]value, n)
	for i := range a {
		a[i] = o.arraySlot(start + i)
		if dense && a[i].K == "hole" {
			a[i] = value{}
		}
	}
	m.Heap[out.R].Items = a
	return out
}
func (m *machine) arrayBuiltin(name string, self value, args []value) value {
	if self.K != "array" {
		m.incompatible("Array", strings.TrimPrefix(name, "array."), self)
	}
	o := m.Heap[self.R]
	n := o.arrayLen()
	first, second, third := arg(args, 0), arg(args, 1), arg(args, 2)
	switch name {
	case "array.join":
		sep := ","
		if first.K != "" {
			sep = m.stringify(first)
		}
		return str(m.arrayJoin(self, sep, nil))
	case "array.slice":
		return m.arrayCopy(o, m.arrayPosition(first, n, 0), m.arrayPosition(second, n, n), false)
	case "array.push":
		m.checkArrayMutation(o, n+len(args), true)
		for i, x := range args {
			m.writeArray(o, n+i, x)
		}
		return num(float64(n + len(args)))
	case "array.pop", "array.shift":
		m.checkArrayMutation(o, max(0, n-1), true)
		if n == 0 {
			return value{}
		}
		i := n - 1
		if name == "array.shift" {
			i = 0
			m.checkArraySize(n)
		}
		r := o.arrayValue(i)
		for j := i + 1; j < n; j++ {
			m.writeArray(o, j-1, o.arraySlot(j))
		}
		m.resizeArray(o, n-1)
		return r
	case "array.unshift", "array.splice", "array.toSpliced":
		start, count, insert := 0, 0, args
		if name != "array.unshift" {
			start = m.arrayPosition(first, n, 0)
			if len(args) > 0 {
				count = n - start
			}
			if len(args) > 1 {
				count = max(0, min(count, m.arrayInteger(second)))
			}
			insert = args[min(len(args), 2):]
		}
		delta := len(insert) - count
		if name != "array.toSpliced" {
			m.checkArrayMutation(o, n+delta, true)
		}
		m.checkArraySize(n + delta)
		if name == "array.toSpliced" {
			out := m.arrayCopy(o, 0, start, true)
			dest := m.Heap[out.R]
			m.charge(64 * (n + delta - start))
			dest.Items = append(dest.Items, insert...)
			for j := start + count; j < n; j++ {
				dest.Items = append(dest.Items, o.arrayValue(j))
			}
			return out
		}
		var removed value
		if name == "array.splice" {
			removed = m.arrayCopy(o, start, start+count, false)
		}
		if delta > 0 {
			m.resizeArray(o, n+delta)
			for j := n - 1; j >= start+count; j-- {
				m.writeArray(o, j+delta, o.arraySlot(j))
			}
		} else if delta < 0 {
			for j := start + count; j < n; j++ {
				m.writeArray(o, j+delta, o.arraySlot(j))
			}
			m.resizeArray(o, n+delta)
		}
		for j, x := range insert {
			m.writeArray(o, start+j, x)
		}
		if name == "array.unshift" {
			return num(float64(n + delta))
		}
		return removed
	case "array.at", "array.with":
		i := m.arrayInteger(first)
		if i < 0 {
			i += n
		}
		if i < 0 || i >= n {
			if name == "array.with" {
				m.fail("RangeError", "Array.with index is out of range.")
			}
			return value{}
		}
		if name == "array.at" {
			return o.arrayValue(i)
		}
		out := m.arrayCopy(o, 0, n, true)
		m.Heap[out.R].Items[i] = second
		return out
	case "array.indexOf", "array.lastIndexOf", "array.includes":
		i, step := m.arrayPosition(second, n, 0), 1
		if name == "array.lastIndexOf" {
			i, step = n-1, -1
			if len(args) > 1 {
				i = m.arrayInteger(second)
				if i < 0 {
					i += n
				}
				i = min(i, n-1)
			}
		}
		includes := name == "array.includes"
		// Search sparse tails by their actual keys instead of scanning billions of holes.
		if o.SparseLength > 0 && i >= 0 && i < n {
			best := -1
			for _, k := range m.keys(self) {
				j, ok := arrayIndex(k)
				if !ok || j >= n || (j-i)*step < 0 {
					continue
				}
				if includes && first.K == "" && j > i {
					return boolean(true)
				}
				x := o.arrayValue(j)
				if x == first || includes && math.IsNaN(x.N) && math.IsNaN(first.N) {
					if includes {
						return boolean(true)
					}
					best = j
					if step > 0 {
						break
					}
				}
				if includes && first.K == "" {
					i++
				}
			}
			if includes {
				return boolean(first.K == "" && i < n)
			}
			return num(float64(best))
		}
		for ; i >= 0 && i < n; i += step {
			x := o.Items[i]
			if includes {
				if x == first || x.K == "hole" && first.K == "" || math.IsNaN(x.N) && math.IsNaN(first.N) {
					return boolean(true)
				}
			} else if x == first {
				return num(float64(i))
			}
		}
		if includes {
			return boolean(false)
		}
		return num(-1)
	case "array.reverse", "array.toReversed":
		if name == "array.toReversed" {
			self = m.arrayCopy(o, 0, n, true)
			o = m.Heap[self.R]
		} else if n > 1 {
			m.checkArrayMutation(o, n, false)
		}
		m.checkArraySize(n)
		for i := 0; i < n/2; i++ {
			j := n - i - 1
			x, y := o.arraySlot(i), o.arraySlot(j)
			m.writeArray(o, i, y)
			m.writeArray(o, j, x)
		}
		return self
	case "array.fill":
		m.checkArrayMutation(o, n, false)
		start, end := m.arrayPosition(second, n, 0), m.arrayPosition(third, n, n)
		m.checkArraySize(end - start)
		for i := start; i < end; i++ {
			m.writeArray(o, i, first)
		}
		return self
	case "array.concat":
		out := m.arrayCopy(o, 0, n, false)
		dest := m.Heap[out.R]
		for _, v := range args {
			if v.K != "array" {
				m.charge(64)
				dest.Items = append(dest.Items, v)
				continue
			}
			other := m.Heap[v.R]
			size := other.arrayLen()
			m.checkArraySize(len(dest.Items) + size)
			m.charge(64 * size)
			for j := 0; j < size; j++ {
				dest.Items = append(dest.Items, other.arraySlot(j))
			}
		}
		return out
	case "array.flat":
		depth := 1
		if first.K != "" {
			depth = min(256, m.arrayInteger(first))
		}
		out := m.array(nil)
		dest := m.Heap[out.R]
		var visit func(*object, int)
		visit = func(src *object, d int) {
			m.checkArraySize(src.arrayLen())
			for j := 0; j < src.arrayLen(); j++ {
				x := src.arraySlot(j)
				m.charge(64)
				if d > 0 && x.K == "array" {
					visit(m.Heap[x.R], d-1)
				} else if x.K != "hole" {
					dest.Items = append(dest.Items, x)
				}
			}
		}
		visit(o, depth)
		return out
	case "array.copyWithin":
		m.checkArrayMutation(o, n, false)
		if len(args) > 3 {
			n = int(args[3].N)
		}
		target, start, end := m.arrayPosition(first, n, 0), m.arrayPosition(second, n, 0), m.arrayPosition(third, n, n)
		count := min(end-start, n-target)
		m.checkArraySize(count)
		for j := 0; j < count; j++ {
			i := j
			if target > start {
				i = count - j - 1
			}
			m.writeArray(o, target+i, o.arraySlot(start+i))
		}
		return self
	case "array.keys", "array.entries", "array.values":
		return m.newCollectionIterator(self, name[6:])
	}
	m.fail("TypeError", "Unknown method "+name)
	return value{}
}

// The implicit array-to-string conversion looks up join; an explicit call to
// Array.prototype.join always performs the built-in operation.
func (m *machine) arrayString(v value, path []int) string {
	join := m.boundaryRead(v, "join")
	if join == native("array.directJoin") {
		return m.arrayJoin(v, ",", path)
	}
	if unary("typeof", join).S != "function" {
		return "[object Array]"
	}
	x := m.boundaryCall(join, v)
	if x.R != 0 {
		m.fail("TypeError", "Cannot convert object to primitive value.")
	}
	return x.text()
}
func (m *machine) arrayJoin(v value, sep string, path []int) string {
	if slices.Contains(path, v.R) {
		return ""
	}
	if len(path) > 256 {
		m.fail("RangeError", "Maximum call stack size exceeded")
	}
	path = append(path, v.R)
	o := m.Heap[v.R]
	m.checkArraySize(o.arrayLen())
	var out strings.Builder
	add := func(s string) {
		if len(s) > maxMaterializedArray-out.Len() {
			m.fail("RangeError", "Invalid string length")
		}
		m.charge(len(s))
		out.WriteString(s)
	}
	n := o.arrayLen()
	for i := 0; i < n; i++ {
		if i > 0 {
			add(sep)
		}
		x := o.arrayValue(i)
		if x.K == "array" {
			add(m.arrayString(x, path))
		} else if x.K == "object" && m.Heap[x.R].Class == "" {
			add(m.numericCoerce(x, "string").text())
		} else if !x.nullish() {
			add(m.stringify(x))
		}
	}
	return out.String()
}
func (m *machine) defaultSort(v value) value {
	return m.sortArray(v, "sort")
}

func (m *machine) sortArray(v value, method string) value {
	o := m.Heap[v.R]
	n := o.arrayLen()
	if n > maxMaterializedArray {
		m.fail("RangeError", "Out of memory")
	}
	m.checkArrayMutation(o, n, false)
	a := o.Items
	copyBack := o.SparseLength > 0 || o.NonExtensible || o.Sealed
	if copyBack {
		a = m.Heap[m.arrayCopy(o, 0, n, false).R].Items
	}
	numeric, objects, count := true, false, 0
	var single value
	for _, x := range a {
		switch x.K {
		case "", "hole":
			continue
		case "number", "bigint":
		case "string", "null", "boolean", "array":
			numeric = false
		case "object":
			if m.Heap[x.R].Class != "Date" {
				objects = true
			}
		default:
			objects = true
		}
		single = x
		count++
	}
	if objects {
		if count > 1 {
			m.fail("TypeError", method+" without a comparator needs numbers or strings; pass a comparator for objects, e.g. (a, b) => a.age - b.age")
		}
		if single.K == "object" {
			m.numericCoerce(single, "string")
		}
	}
	rank := func(x value) int {
		if x.K == "hole" {
			return 3
		}
		if x.K == "" {
			return 2
		}
		if numeric && math.IsNaN(x.N) {
			return 1
		}
		return 0
	}
	asNumber := func(x value) value {
		if x.K == "object" && m.Heap[x.R].Class == "Date" {
			return m.numericPrimitive(x)
		}
		return x
	}
	slices.SortStableFunc(a, func(x, y value) int {
		if d := rank(x) - rank(y); d != 0 {
			return d
		}
		if numeric {
			x, y = asNumber(x), asNumber(y)
			if x.K == "bigint" || y.K == "bigint" {
				if m.bigBinary("<", x, y).truth() {
					return -1
				}
				if m.bigBinary(">", x, y).truth() {
					return 1
				}
				return 0
			}
			return cmp.Compare(x.N, y.N)
		}
		return strings.Compare(m.stringify(x), m.stringify(y))
	})
	if copyBack {
		for i, x := range a {
			m.writeArray(o, i, x)
		}
	}
	return v
}
