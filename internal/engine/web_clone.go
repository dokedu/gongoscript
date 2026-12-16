package engine

import "strings"

// Register a destination before walking its children. The same source
// object, including a backing ArrayBuffer, must always map to one clone.
func (m *machine) webClone(v value, seen map[int]value, depth int) value {
	reject := func(kind string) { m.fail("TypeError", "DataCloneError: "+kind+" could not be cloned.") }
	if depth > 256 {
		reject("a deeply nested value")
	}
	switch v.K {
	case "closure", "native", "bound", "class":
		reject("a function")
	case "host", "namespace":
		reject("a namespace reference")
	case "symbol":
		reject("a symbol")
	case "promise":
		reject("an un-awaited Promise")
	case "generator":
		reject("an iterator")
	case "object", "array":
	default:
		return v
	}
	if cached, ok := seen[v.R]; ok {
		return cached
	}
	if x, ok := m.typedClone(v, seen); ok {
		return x
	}
	o := m.Heap[v.R]
	clone := func(x value) value { return m.webClone(x, seen, depth+1) }
	switch o.Class {
	case "Iterator", "Array Iterator":
		reject("an iterator")
	case "URL", "URLSearchParams", "Headers", "WeakMap", "WeakSet":
		reject("a " + o.Class)
	case "RegExp", "Date":
		x := m.webNew(o.Class)
		seen[v.R] = x
		data := *o.Web
		data.LastIndex = 0
		m.Heap[x.R].Web = &data
		return x
	}
	result := m.alloc(v.K)
	seen[v.R] = result
	out := m.Heap[result.R]
	if o.Collection != nil {
		out.Class = o.Class
		out.Proto = o.Proto
		out.Collection = &collection{Slots: map[value]int{}}
		for i, key := range o.Collection.Keys {
			if key.K == "hole" {
				continue
			}
			m.collectionMethod("set", result, []value{clone(key), clone(o.Collection.Values[i])})
		}
		return result
	}
	if strings.HasSuffix(o.Class, "Error") {
		out.Class = o.Class
		out.Failure = o.Failure
		for _, k := range []string{"name", "message", "cause", "errors", "stack"} {
			if x, ok := o.Props[k]; ok {
				out.hidden(k, clone(x))
			}
		}
		return result
	}
	if v.K == "array" {
		m.charge(64 * len(o.Items))
		out.Items = make([]value, len(o.Items))
		out.SparseLength = o.SparseLength
		for i, x := range o.Items {
			out.Items[i] = clone(x)
		}
	}
	for _, k := range o.Keys {
		if !o.Hidden[k] && !metadataSymbolKey(k) {
			m.set(result, k, clone(m.boundaryRead(v, k)))
		}
	}
	return result
}
