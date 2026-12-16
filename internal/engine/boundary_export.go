package engine

import (
	"fmt"
	"math"
	"strconv"
)

// Host arguments are validated before conversion, so an unsupported value cannot
// silently disappear from an object or turn into null in an array.
func (m *machine) checkHost(name string, args []value) {
	seen := map[int]bool{}
	var inspect func(value, int) string
	inspect = func(v value, depth int) string {
		m.charge(8)
		if depth > boundaryDepth {
			return "deeply nested value"
		}
		switch v.K {
		case "bigint":
			return "bigint"
		case "promise":
			return "promise"
		case "native", "closure", "bound", "class":
			return "function"
		case "host", "namespace":
			return "namespace reference"
		case "generator":
			return "generator"
		case "symbol":
			return "symbol"
		case "object", "array":
			if seen[v.R] {
				return "cyclic value"
			}
			seen[v.R] = true
			defer delete(seen, v.R)
			o := m.Heap[v.R]
			if o.Typed != nil {
				return ""
			}
			for _, x := range o.Items {
				if bad := inspect(x, depth+1); bad != "" {
					return bad
				}
			}
			for _, k := range o.Keys {
				if !o.Hidden[k] {
					if bad := inspect(o.Props[k], depth+1); bad != "" {
						return bad
					}
				}
			}
			if o.Collection != nil {
				for i, k := range o.Collection.Keys {
					if k.K == "hole" {
						continue
					}
					if bad := inspect(k, depth+1); bad != "" {
						return bad
					}
					if bad := inspect(o.Collection.Values[i], depth+1); bad != "" {
						return bad
					}
				}
			}
		}
		return ""
	}
	for i, v := range args {
		if bad := inspect(v, 0); bad != "" {
			m.invalid(fmt.Sprintf("Argument %d to %s contains a %s, which cannot be passed to the host.", i+1, name, bad))
		}
	}
}

func (m *machine) export(v value, depth int) any {
	// Program results are converted after the last VM frame has returned.
	if m.done {
		defer func() {
			if r := recover(); r != nil {
				if ex, ok := r.(thrown); ok {
					panic(m.failure(ex.v))
				}
				panic(r)
			}
		}()
	}
	return m.exportData(m.toJSON(v, ""), depth, map[int]bool{})
}

// A shared subgraph is copied once per occurrence; only ancestors count as
// cycles. Charge each visit so a DAG cannot expand beyond the allocation limit.
func (m *machine) exportData(v value, depth int, path map[int]bool) any {
	m.charge(32)
	if depth > boundaryDepth || v.R != 0 && path[v.R] {
		panic(&Failure{"InvalidDataValue", "cyclic or deeply nested result"})
	}
	if out, ok := m.typedExport(v); ok {
		return out
	}
	switch v.K {
	case "string":
		m.charge(len(v.S))
		return v.S
	case "number":
		if !math.IsNaN(v.N) && !math.IsInf(v.N, 0) {
			return v.N
		}
	case "boolean":
		return v.truth()
	case "bigint":
		panic(&Failure{"InvalidDataValue", "cannot export bigint"})
	case "symbol":
		return map[string]any{}
	case "array", "object", "generator":
		path[v.R] = true
		defer delete(path, v.R)
		o := m.Heap[v.R]
		if o.Class == "Set" && o.Collection != nil {
			m.charge(len(o.Collection.Slots) * 16)
			out := make([]any, 0, len(o.Collection.Slots))
			for _, x := range o.Collection.Keys {
				if x.K == "hole" {
					continue
				}
				out = append(out, m.exportData(m.toJSON(x, strconv.Itoa(len(out))), depth+1, path))
			}
			return out
		}
		if v.K == "array" && o.Class != "Arguments" {
			n := o.arrayLen()
			m.charge(n * 16)
			out := make([]any, n)
			for i := range out {
				k := strconv.Itoa(i)
				out[i] = m.exportData(m.toJSON(m.boundaryRead(v, k), k), depth+1, path)
			}
			return out
		}
		out := map[string]any{}
		for _, k := range m.boundaryKeys(v) {
			x := m.toJSON(m.boundaryRead(v, k), k)
			if !boundaryOmit(x) {
				m.charge(len(k) + 64)
				out[k] = m.exportData(x, depth+1, path)
			}
		}
		return out
	}
	return nil
}
