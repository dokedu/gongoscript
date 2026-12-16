package engine

import (
	"fmt"
	"github.com/dokedu/gongoscript/internal/jsstring"
	"slices"
	"strings"
)

// Failure identifies a language-level error separately from Go execution limits.
type Failure struct{ Kind, Message string }

func (e *Failure) Error() string { return e.Message }

func (m *machine) exception(name, msg, kind string) value {
	v := m.alloc("object")
	obj := m.Heap[v.R]
	obj.Class = name
	obj.Failure = kind
	obj.Props = map[string]value{"name": str(name)}
	obj.hidden("message", str(msg))
	m.captureStack(obj)
	return v
}
func (m *machine) fail(name, msg string) { panic(thrown{m.exception(name, msg, "ExecutionFailure")}) }
func (m *machine) invalid(msg string) {
	panic(thrown{m.exception("TypeError", msg, "InvalidDataValue")})
}
func (m *machine) failure(v value) error {
	kind := "ExecutionFailure"
	if v.K == "object" {
		o := m.Heap[v.R]
		if o.Failure != "" {
			kind = o.Failure
		}
		if msg := o.Props["message"]; msg.K == "string" {
			return &Failure{kind, msg.S}
		}
	}
	return &Failure{kind, v.text()}
}
func (m *machine) stringify(v value) string {
	if text, ok := m.typedString(v); ok {
		return text
	}
	if v.K == "closure" || v.K == "native" || v.K == "class" || v.K == "bound" {
		return m.functionSource(v)
	}
	if v.K == "object" && m.Heap[v.R].Class == "Iterator" {
		name := m.Heap[v.R].Name
		if name == "" {
			name = "Generator"
		}
		return "[object " + name + "]"
	}
	if v.K == "generator" {
		return "[object Generator]"
	}
	if v.K == "object" && (m.Heap[v.R].Class == "Iterator" || m.Heap[v.R].Collection != nil) {
		return m.builtin("Object.toString", v, nil).S
	}
	if v.K == "promise" {
		return "[object Promise]"
	}
	if v.K == "object" && m.ownerOf(v, "Symbol.toPrimitive") != nil {
		return m.numericCoerce(v, "string").text()
	}
	if v.K == "object" {
		if fn := m.Heap[v.R].Props["toString"]; fn.K == "closure" {
			x := m.boundaryCall(fn, v)
			if x.R == 0 {
				return x.text()
			}
		}
	}
	if s, ok := m.webString(v); ok {
		return s
	}
	if v.K == "object" {
		o := m.Heap[v.R]
		if strings.HasSuffix(o.Class, "Error") {
			name, msg := o.Props["name"].text(), o.Props["message"].text()
			if owner := m.ownerOf(o.Proto, "name"); owner != nil && owner.Getters["name"].K != "" {
				name = m.boundaryCall(owner.Getters["name"], v).text()
			}
			if msg != "" {
				return name + ": " + msg
			}
			return name
		}
	}
	if v.K == "array" {
		return m.builtin("array.join", v, nil).S
	}
	if v.K == "object" {
		if m.ownerOf(v, "Symbol.toStringTag") != nil {
			return m.builtin("Object.toString", v, nil).S
		}
	}
	return v.text()
}
func (m *machine) instanceOf(x, ctor value) bool {
	if ctor.K == "class" {
		proto := m.Heap[ctor.R].Props["prototype"]
		for i := 0; i < 256; i++ {
			x = m.prototype(x)
			if x.nullish() {
				break
			}
			if x == proto {
				return true
			}
		}
		return false
	}
	if ctor.K != "native" && ctor.K != "closure" {
		m.fail("TypeError", "The right-hand side of 'instanceof' is not callable.")
	}
	if ctor.K == "closure" {
		if m.Heap[ctor.R].Props["prototype"].R == 0 {
			m.fail("TypeError", "The right-hand side of 'instanceof' has no 'prototype' object.")
		}
		return x.K == "generator" && m.Heap[x.R].PC == ctor.R
	}
	switch ctor.S {
	case "Promise":
		return x.K == "promise"
	case "Array":
		return x.K == "array"
	case "Object":
		return x.K != "host" && x.R != 0 && m.Heap[x.R].Proto.K != "null"
	case "Function":
		return unary("typeof", x).S == "function"
	}
	if x.K != "object" {
		return false
	}
	class := m.Heap[x.R].Class
	if class == "Buffer" && ctor.S == "Uint8Array" {
		return true
	}
	return class != "" && (class == ctor.S || ctor.S == "Error" && strings.HasSuffix(class, "Error"))
}
func (m *machine) construct(t *task, n int) {
	idx := len(t.Stack) - n - 1
	ctor := t.Stack[idx]
	if ctor.K == "class" {
		args := t.Stack[idx+1:]
		t.Stack = t.Stack[:idx-1]
		m.instantiate(t, ctor, value{}, args)
		return
	}
	if ctor.K == "native" {
		if m.typedConstructor(ctor.S) || m.webConstructor(ctor.S) || m.collectionsConstructor(ctor.S) {
			m.call(t, n)
			return
		}
		switch ctor.S {
		case "Map", "Set":
			t.Stack[idx] = m.Heap[1].Props["__new"+ctor.S]
		case "Function":
			m.fail("TypeError", "The Function constructor is not supported; write the function inline.")
		case "Promise":
			if unary("typeof", arg(t.Stack[idx+1:], 0)).S != "function" {
				m.fail("TypeError", "new Promise(...) expects an executor function (e.g. new Promise((resolve, reject) => { ... })).")
			}
			if m.restrictedCallback(t.Stack[idx+1]) {
				m.fail("TypeError", "new Promise(...) cannot use this callable as an executor; wrap it in an arrow function, e.g. (resolve, reject) => fn(resolve, reject).")
			}
			t.Stack[idx] = m.Heap[1].Props["__promise"]
		case "Error", "RangeError", "TypeError", "ReferenceError", "SyntaxError", "AggregateError", "Array", "Object":
		default:
			m.fail("TypeError", fmt.Sprintf("new %s(...) is not supported; call %s(...) without new instead.", ctor.S, ctor.S))
		}
		m.call(t, n)
		return
	}
	if ctor.K == "closure" {
		m.fail("TypeError", m.callee(t)+" is not a constructor: only classes can be constructed with new. Use a class, or call it as a function that returns an object.")
	}
	m.fail("TypeError", m.callee(t)+" is not a constructor.")
}

func (m *machine) callee(t *task) string {
	if len(t.Frames) > 0 && t.frame().PC > 0 {
		if s := m.instruction(t.frame().PC - 1).callee; s != "" {
			return s
		}
	}
	return "The called value"
}

func (m *machine) functionSource(v value) string {
	if unary("typeof", v).S != "function" {
		m.fail("TypeError", "Function.prototype.toString requires a callable receiver.")
	}
	o := m.Heap[v.R]
	name := o.Name
	if v.K == "closure" || v.K == "class" {
		if o.PC >= len(library) {
			ins := m.instruction(o.PC)
			source := m.sourceAt(o.PC)
			if ins.start >= 0 && ins.end > ins.start && ins.end <= len(source) {
				return strings.TrimSpace(source[ins.start:ins.end])
			}
		}
		name = strings.TrimPrefix(name, "__")
	} else if v.K == "native" || v.K == "host" {
		name = v.S[strings.LastIndexByte(v.S, '.')+1:]
	}
	return "function " + name + "() { [native code] }"
}

func (m *machine) captureStack(o *object) {
	o.hidden("stack", value{K: "lazyStack"})
	if len(m.Tasks) == 0 {
		return
	}
	task := m.Tasks[0]
	frames := task.Frames
	asyncFrame := -1
	if task.Caller > len(library) || task.Resumed {
		if task.Resumed {
			for _, parent := range m.Tasks[1:] {
				if parent.Wait == task.Promise && len(parent.Frames) > 0 {
					frames = append([]frame{*parent.frame()}, frames...)
					asyncFrame = 0
					break
				}
			}
		} else {
			frames = append(slices.Clone(task.CallerFrames), frames...)
		}
	}
	var trace strings.Builder
	count := 0
	for i := len(frames) - 1; i >= 0 && count < 10; i-- {
		f := frames[i]
		if f.PC <= len(library) || f.PC > len(library)+len(m.code) {
			continue
		}
		ins := m.instruction(f.PC - 1)
		source := m.sourceAt(f.PC - 1)
		if ins.start < 0 || ins.start > len(source) {
			continue
		}
		name := ""
		if f.Function != 0 {
			fn := m.Heap[f.Function]
			if ins.initializer {
				name = "<instance_members_initializer>"
			} else if m.instruction(fn.PC).name == "implicit" {
				continue
			} else {
				name = fn.Name
				if name == "" {
					name = "<anonymous>"
				}
			}
		}
		before := source[:ins.start]
		line := strings.Count(before, "\n") + 1
		col := len(jsstring.Encode(before[strings.LastIndexByte(before, '\n')+1:])) + 1
		loc := fmt.Sprintf("<program>:%d:%d", line, col)
		if name != "" {
			loc = name + " (" + loc + ")"
		}
		if i == asyncFrame {
			loc = "async " + loc
		}
		trace.WriteString("\n    at " + loc)
		count++
	}
	o.Trace = trace.String()
}
func (m *machine) stackString(o *object) value {
	name, msg := o.Props["name"], o.Props["message"]
	header := o.Class
	if name.K == "string" {
		header = name.S
	}
	if msg.K == "string" && msg.S != "" {
		if header != "" {
			header += ": "
		}
		header += msg.S
	}
	v := str(header + o.Trace)
	o.Props["stack"] = v
	o.Trace = ""
	return v
}
