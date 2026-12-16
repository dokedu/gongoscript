package engine

import (
	"fmt"
	"strings"
)

const beforeSuper = "Must call super constructor in derived class before accessing 'this' or returning from derived constructor"

func (o *object) hidden(k string, v value) {
	if o.Hidden == nil {
		o.Hidden = make(map[string]bool)
	}
	o.Hidden[k] = true
	o.put(k, v)
}
func (m *machine) newClass(name string, base value) value {
	if base.K != "" && base.K != "class" {
		if base.K == "null" {
			m.fail("TypeError", "Classes extending null are not supported.")
		}
		if base.K == "native" {
			if !strings.HasSuffix(base.S, "Error") {
				m.fail("TypeError", "Extending the built-in "+base.S+" is not supported. Only classes and Error types can be extended.")
			}
		} else {
			m.fail("TypeError", "Class extends value a "+unary("typeof", base).S+" is not a constructor or null.")
		}
	}
	c := m.alloc("class")
	o := m.Heap[c.R]
	o.ClassName = name
	o.Name = name
	o.Proto = base
	o.Derived = base.K != ""
	proto := m.alloc("object")
	if base.K != "" {
		m.Heap[proto.R].Proto = m.get(base, "prototype")
	}
	o.hidden("length", num(0))
	o.hidden("name", str(name))
	o.hidden("prototype", proto)
	m.Heap[proto.R].hidden("constructor", c)
	return c
}

func (m *machine) accessor(v value, k string, fn value, kind string, hidden bool) {
	o := m.Heap[v.R]
	if o.Getters == nil {
		o.Getters = map[string]value{}
		o.Setters = map[string]value{}
	}
	if kind == "get" || kind == "getter" {
		o.Getters[k] = fn
		kind = "get"
	} else {
		o.Setters[k] = fn
		kind = "set"
	}
	if fn.K == "closure" {
		m.Heap[fn.R].Home = v.R
		m.Heap[fn.R].Name = kind + " " + k
	}
	if hidden {
		o.hidden(k, value{})
	} else {
		o.put(k, value{})
	}
}
func (m *machine) methodDef(c value, k string, fn value, ins instruction) {
	target := c
	if ins.binding != "static" {
		target = m.Heap[c.R].Props["prototype"]
	} else if k == "prototype" {
		m.fail("TypeError", "Classes may not have a static property named 'prototype'.")
	}
	f := m.Heap[fn.R]
	f.Home = target.R
	f.Owner = c.R
	f.Name = k
	if ins.name == "" {
		m.Heap[target.R].hidden(k, fn)
	} else {
		m.accessor(target, k, fn, ins.name, true)
	}
}
func (m *machine) classConstructor(c, fn value) {
	o := m.Heap[c.R]
	o.Ctor = fn.R
	f := m.Heap[fn.R]
	f.Owner = c.R
	f.Name = o.ClassName
	f.Home = o.Props["prototype"].R
	o.Props["length"] = m.get(fn, "length")
}
func (m *machine) instantiate(t *task, c, instance value, args []value) {
	o := m.Heap[c.R]
	if instance.K == "" {
		instance = m.alloc("object")
		obj := m.Heap[instance.R]
		obj.Proto = o.Props["prototype"]
		obj.ClassName = o.ClassName
	}
	t.push(instance)
	// A static initializer can run before the constructor is installed.
	if o.Ctor == 0 {
		t.push(value{})
	} else {
		t.push(value{K: "closure", R: o.Ctor})
	}
	t.Stack = append(t.Stack, args...)
	m.call(t, len(args))
	f := t.frame()
	f.Instance = instance.R
	f.Derived = o.Derived
	if o.Derived {
		m.Heap[f.Local].Props["this"] = value{K: "uninitializedThis"}
	}
}
func (m *machine) superCall(t *task, args []value) {
	f := t.frame()
	if !f.Derived {
		m.fail("SyntaxError", "super() inside an arrow function is not supported. Call super() directly in the constructor.")
	}
	if m.Heap[f.Local].Props["this"].K != "uninitializedThis" {
		m.fail("ReferenceError", "Super constructor may only be called once")
	}
	base := m.Heap[m.Heap[f.Function].Owner].Proto
	instance := value{K: "object", R: f.Instance}
	if base.K == "class" {
		m.instantiate(t, base, instance, args)
		t.frame().SuperCall = true
		return
	}
	o := m.Heap[f.Instance]
	o.Class = base.S
	o.Failure = "ExecutionFailure"
	if base.S == "AggregateError" {
		o.put("errors", arg(args, 0))
		if len(args) > 0 {
			args = args[1:]
		}
	}
	msg := ""
	if a := arg(args, 0); a.K != "" {
		msg = a.text()
	}
	o.hidden("message", str(msg))
	m.captureStack(o)
	o.Props["name"] = str(base.S)
	if b := arg(args, 1); b.K == "object" && m.has(b, "cause") {
		o.hidden("cause", m.get(b, "cause"))
	}
	m.Heap[f.Local].Props["this"] = instance
	t.push(instance)
}
func (m *machine) prototype(v value) value {
	if v.R != 0 && m.Heap[v.R].Proto.K != "" {
		return m.Heap[v.R].Proto
	}
	switch v.K {
	case "array":
		return m.builtinPrototype("Array")
	case "object":
		if name := m.Heap[v.R].Class; name != "" {
			return m.builtinPrototype(name)
		}
		return m.builtinPrototype("Object")
	case "symbol":
		return m.builtinPrototype("Symbol")
	case "promise":
		return m.builtinPrototype("Promise")
	case "string":
		return m.builtinPrototype("String")
	case "number":
		return m.builtinPrototype("Number")
	case "boolean":
		return m.builtinPrototype("Boolean")
	case "bigint":
		return m.builtinPrototype("BigInt")
	case "closure", "native", "class", "bound":
		return m.builtinPrototype("Function")
	}
	return value{}
}
func (m *machine) builtinPrototype(name string) value {
	root := m.Heap[1]
	ctor := root.Props[name]
	if ctor.R != 0 {
		return m.Heap[ctor.R].Props["prototype"]
	}
	return value{}
}
func (m *machine) ownerOf(v value, k string) *object {
	for i := 0; i < 256; i++ {
		if v.R != 0 {
			obj := m.Heap[v.R]
			if _, ok := obj.Props[k]; ok {
				return obj
			}
		}
		v = m.prototype(v)
		if v.nullish() {
			return nil
		}
	}
	m.fail("RangeError", "Maximum call stack size exceeded")
	return nil
}
func (m *machine) readProperty(t *task, v value, k string, method bool) {
	receiver := v
	if v.K == "super" {
		_, receiver = m.find(t.frame().Env, "this")
		v = m.prototype(value{K: "object", R: v.R})
		if v.nullish() {
			v = m.builtinPrototype("Object")
		}
	}
	if method {
		t.push(receiver)
	}
	if !v.nullish() && !v.lazyNamespace() {
		if o := m.ownerOf(v, k); o != nil {
			if fn := o.Getters[k]; fn.K != "" {
				t.push(receiver)
				t.push(fn)
				m.call(t, 0)
				return
			}
			if o != m.Heap[v.R] && o != m.Heap[m.builtinPrototype("Object").R] && o.Props[k].K != "" && !(v.K == "array" && m.has(v, k)) {
				t.push(o.Props[k])
				return
			}
		}
	}
	t.push(m.get(v, k))
}
func (m *machine) writeProperty(t *task, v value, k string, x value) {
	receiver := v
	if v.K == "super" {
		_, receiver = m.find(t.frame().Env, "this")
		v = m.prototype(value{K: "object", R: v.R})
	}
	if o := m.ownerOf(v, k); o != nil {
		if setter := o.Setters[k]; setter.K != "" {
			t.push(receiver)
			t.push(setter)
			t.push(x)
			depth := len(t.Frames)
			m.call(t, 1)
			if len(t.Frames) > depth {
				t.frame().Override = &x
			} else {
				t.pop()
				t.push(x)
			}
			return
		}
		if o.Getters[k].K != "" {
			if m.typedSet(receiver, k, x) {
				t.push(x)
				return
			}
			desc := "a data object"
			if m.Heap[receiver.R].Collection != nil {
				desc = m.collectionDescription(receiver)
			}
			m.fail("TypeError", fmt.Sprintf("Cannot set property '%s' of %s which has only a getter.", k, desc))
		}
	}
	if receiver.K == "array" {
		m.guardCycle(receiver, x, "Array assignment")
	} else {
		m.guardCycle(receiver, x, "Object assignment")
	}
	m.set(receiver, k, x)
	t.push(x)
}
