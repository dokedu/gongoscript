package engine

import (
	"strconv"
	"strings"
	"time"
)

func (m *machine) console(method string, args []value) {
	state := m.Heap[m.Heap[1].Props["\x00console"].R]
	level := int(state.Props["level"].N)
	emit := func(prefix, s string) {
		m.charge(32 + len(s) + len(prefix) + 2*level*(1+strings.Count(s, "\n")))
		indent := strings.Repeat("  ", level)
		if level > 0 {
			s = indent + strings.ReplaceAll(s, "\n", "\n"+indent)
		}
		m.Logs = append(m.Logs, prefix+s)
	}
	a := arg(args, 0)
	prefix, lead := "", ""
	switch method {
	case "warn":
		prefix = "[warn] "
	case "error":
		prefix = "[error] "
	case "dir", "dirxml":
		args = []value{a}
	case "clear":
		state.put("level", num(0))
		return
	case "table":
		emit("", m.consoleTable(a, arg(args, 1)))
		return
	case "groupEnd":
		state.put("level", num(float64(max(0, level-1))))
		return
	case "group", "groupCollapsed":
		state.put("level", num(float64(level+1)))
		if len(args) == 0 {
			return
		}
	case "assert":
		if a.truth() {
			return
		}
		args = args[min(len(args), 1):]
		prefix = "[error] "
		lead = "Assertion failed"
		if arg(args, 0).K == "string" {
			lead += ":"
		}
	case "trace":
		prefix = "[error] "
		lead = "Trace"
		if len(args) > 0 {
			lead += ":"
		}
	case "count", "countReset", "time", "timeEnd", "timeLog":
		label := "default"
		if a.K != "" {
			label = m.stringify(a)
		}
		m.charge(len(label) + 64)
		if method == "count" || method == "countReset" {
			k := "count:" + label
			count := state.Props[k].N
			if method == "countReset" {
				if count == 0 {
					emit("[warn] ", "Count for '"+label+"' does not exist")
				}
				state.put(k, num(0))
				return
			}
			count++
			state.put(k, num(count))
			emit("", label+": "+num(count).text())
			return
		}
		k := "time:" + label
		start := state.Props[k]
		var now float64
		if m.Workflow != nil {
			now = float64(m.Workflow.UnixMilli) * 1000
		} else {
			now = float64(time.Now().UnixMicro())
		}
		if method == "time" {
			if start.K != "" {
				emit("[warn] ", "Label '"+label+"' already exists for console.time()")
			} else {
				state.put(k, num(now))
			}
			return
		}
		if start.K == "" {
			emit("[warn] ", "No such label '"+label+"' for console."+method+"()")
			return
		}
		if method == "timeEnd" {
			state.put(k, value{})
			args = nil
		} else {
			args = args[min(len(args), 1):]
		}
		lead = label + ": " + num((now-start.N)/1000).text() + "ms"
	}
	w := boundaryWriter{m: m, path: make(map[int]bool)}
	w.write(lead)
	for i, x := range args {
		if i != 0 || lead != "" {
			w.write(" ")
		}
		w.display(x, 0)
	}
	emit(prefix, w.b.String())
}

func (w *boundaryWriter) display(v value, depth int) {
	m := w.m
	o := m.Heap[v.R]
	if depth > boundaryDepth {
		w.write("[...]")
		return
	}
	if v.R != 0 {
		if w.path[v.R] {
			w.write("[Circular]")
			return
		}
		w.path[v.R] = true
		defer delete(w.path, v.R)
	}
	switch v.K {
	case "string":
		if depth == 0 {
			w.write(v.S)
		} else {
			w.quote(v.S)
		}
	case "bigint":
		w.write(v.S + "n")
	case "symbol":
		w.write("Symbol(" + v.S + ")")
	case "hole":
		return
	case "promise":
		w.write("[Promise (await it to get its value)]")
	case "class":
		name := o.ClassName
		if name == "" {
			name = "(anonymous)"
		}
		if o.Derived && o.Proto.R != 0 {
			name += " extends " + m.Heap[o.Proto.R].ClassName
		}
		w.write("[class " + name + "]")
	case "native", "closure", "host", "bound", "namespace", "generator":
		w.write("[opaque reference]")
	case "array":
		w.write("[")
		for i := 0; i < o.arrayLen(); i++ {
			if i > 0 {
				w.write(",")
			}
			w.display(o.arraySlot(i), depth+1)
		}
		w.write("]")
	case "object":
		if boundaryError(o) {
			w.write(m.stringify(v))
			return
		}
		if o.Class == "WeakSet" || o.Class == "WeakMap" {
			w.write(o.Class + " { <items unknown> }")
			return
		}
		if c := o.Collection; c != nil {
			w.write(o.Class + "(" + strconv.Itoa(len(c.Slots)) + ") [")
			first := true
			for i, key := range c.Keys {
				if key.K == "hole" {
					continue
				}
				if !first {
					w.write(",")
				}
				first = false
				if o.Class == "Map" {
					w.write("[")
					w.display(key, depth+1)
					w.write(",")
				}
				w.display(c.Values[i], depth+1)
				if o.Class == "Map" {
					w.write("]")
				}
			}
			w.write("]")
			return
		}
		if text, ok := m.typedInspect(v); ok {
			w.write(text)
			return
		}
		if o.Class == "Headers" && o.Web != nil {
			w.write("Headers ")
			x, _ := m.webJSON(v)
			w.display(x, depth+1)
			return
		}
		if text, ok := m.webString(v); ok {
			w.write(text)
			return
		}
		if o.ClassName != "" {
			w.write(o.ClassName + " ")
		}
		w.write("{")
		for i, k := range m.boundaryKeys(v) {
			if i > 0 {
				w.write(",")
			}
			w.quote(k)
			w.write(":")
			get, set := o.Getters[k].K != "", o.Setters[k].K != ""
			switch {
			case get && set:
				w.write("[Getter/Setter]")
			case get:
				w.write("[Getter]")
			case set:
				w.write("[Setter]")
			default:
				w.display(o.Props[k], depth+1)
			}
		}
		w.write("}")
	default:
		w.write(v.text())
	}
}

// Build the column union in row order. Arrays inside a row are single cells.
func (m *machine) consoleTable(data, columns value) string {
	w := boundaryWriter{m: m, path: make(map[int]bool)}
	if data.K == "" || boundaryOmit(data) || data.K == "promise" {
		w.display(data, 0)
		return w.b.String()
	}
	type row struct {
		key   string
		cells map[string]value
	}
	var rows []row
	var names []string
	seen := map[string]bool{}
	add := func(key string) {
		if !seen[key] {
			seen[key] = true
			names = append(names, key)
		}
	}
	fixed := columns.K == "array"
	if fixed {
		for _, c := range m.Heap[columns.R].Items {
			add(c.text())
		}
	}
	appendRow := func(key string, v value) {
		m.charge(96)
		cells := map[string]value{}
		if v.K == "object" {
			for _, k := range m.boundaryKeys(v) {
				if !fixed {
					add(k)
				}
				cells[k] = m.Heap[v.R].Props[k]
			}
		} else {
			if !fixed {
				add("Value")
			}
			cells["Value"] = v
		}
		rows = append(rows, row{key, cells})
	}
	if data.K == "object" || data.K == "array" {
		for _, key := range m.boundaryKeys(data) {
			appendRow(key, m.get(data, key))
		}
	} else {
		appendRow("0", data)
	}
	w.write("(index)")
	for _, name := range names {
		w.write("\t")
		w.write(name)
	}
	for _, r := range rows {
		w.write("\n")
		w.write(r.key)
		for _, name := range names {
			w.write("\t")
			if v := r.cells[name]; v.K != "" {
				w.display(v, 0)
			}
		}
	}
	return w.b.String()
}
