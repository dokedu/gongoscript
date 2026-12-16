package engine

import (
	"encoding/json"

	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// state contains everything required to continue execution. Only the VM owner mutates it.
type state struct {
	Templates                      map[int]value
	Options                        Options
	Deferred                       []int
	Source, ID                     string
	Heap                           []*object
	Tasks                          []*task
	Pending                        []pending
	Logs                           []string
	Instructions, Allocated, Calls int
}

type frame struct {
	Instance             value
	Derived, SuperCall   bool
	Override             *value
	Depth                int
	Function             int
	PC, Env, Base, Local int
	Handlers             []handler
	Pending              []completionRecord
}

type handler struct {
	PC, Env, Stack, Pending int
	Finally                 bool
}
type task struct {
	Caller             int
	CallerFrames       []frame
	Resumed            bool
	Stack              []value
	Frames             []frame
	Promise, Wait      int
	Saved              value
	Generator          int
	Resume, Delegating bool
}

// machine binds snapshot state to process-local code and host functions.
type machine struct {
	*state
	arena    objectArena
	code     []instruction
	limits   Limits
	dispatch func(pending)
	hosts    map[string]Host
	done     bool
	result   value
}

type thrown struct{ v value }

func raise(msg string) { panic(thrown{str(msg)}) }
func (m *machine) charge(n int) {
	if n < 0 || n > m.limits.MaxHeapBytes-m.Allocated {
		panic(ErrHeapLimit)
	}
	m.Allocated += n
}

func (t *task) push(v value) { t.Stack = append(t.Stack, v) }
func (t *task) pop() value {
	i := len(t.Stack) - 1
	v := t.Stack[i]
	t.Stack = t.Stack[:i]
	return v
}
func (t *task) top() value    { return t.Stack[len(t.Stack)-1] }
func (t *task) frame() *frame { return &t.Frames[len(t.Frames)-1] }
func (m *machine) settle(id int, v value, rejected bool) {
	p := m.Heap[id]
	p.Settled = true
	p.Result = v
	p.Rejected = rejected
	// Enqueue newly-ready reactions after jobs that were already runnable.
	n := len(m.Tasks)
	for i := 0; i < n; {
		task := m.Tasks[i]
		if task.Wait != id {
			i++
			continue
		}
		copy(m.Tasks[i:], m.Tasks[i+1:])
		m.Tasks[len(m.Tasks)-1] = task
		n--
	}
}

func (m *machine) finish(t *task, v value, rejected bool) error {
	if t.Generator != 0 {
		return m.endGenerator(t, v, true, rejected)
	}
	m.Tasks = m.Tasks[1:]
	if t.Promise != 0 {
		m.settle(t.Promise, v, rejected)
		return nil
	}
	if rejected {
		return m.failure(v)
	}
	m.result = v
	m.done = true
	return nil
}

func (m *machine) handle(t *task, v value) error {
	return m.transfer(t, completionRecord{Op: "throw", Value: v})
}

func (m *machine) call(t *task, n int) {
	start := len(t.Stack) - n - 2
	receiver, fun, args := t.Stack[start], t.Stack[start+1], t.Stack[start+2:]
	t.Stack = t.Stack[:start]
	switch fun.K {
	case "bound":
		o := m.Heap[fun.R]
		vals := append(slices.Clone(o.Items), args...)
		t.push(o.Receiver)
		t.push(o.Bound)
		t.Stack = append(t.Stack, vals...)
		m.call(t, len(vals))
	case "class":
		m.fail("TypeError", "Class constructor "+m.Heap[fun.R].Name+" cannot be invoked without 'new'")
	case "super":
		m.superCall(t, args)
	case "native":
		if fun.S == "call" || fun.S == "apply" || fun.S == "bind" {
			if receiver.K == "host" && receiver.R != 0 {
				m.fail("TypeError", "Function.prototype."+fun.S+" called on incompatible receiver a namespace reference.")
			}
			if unary("typeof", receiver).S != "function" {
				m.fail("TypeError", "Function.prototype."+fun.S+" called on incompatible receiver "+m.collectionDescription(receiver)+".")
			}
			if fun.S == "bind" {
				b := m.alloc("bound")
				o := m.Heap[b.R]
				o.Bound = receiver
				o.Receiver = arg(args, 0)
				o.Items = slices.Clone(args[min(1, len(args)):])
				o.Name = "bound " + m.get(receiver, "name").S
				t.push(b)
				return
			}
			self := arg(args, 0)
			vals := args[min(1, len(args)):]
			if fun.S == "apply" {
				v := arg(args, 1)
				if !v.nullish() && v.K != "host" && v.K != "native" && v.R == 0 || v.K == "host" {
					m.fail("TypeError", "Function.prototype.apply expects an array-like argument list.")
				}
				vals = m.Heap[v.R].Items
				if v.K == "array" {
					vals = slices.Clone(vals)
					for i, x := range vals {
						if x.K == "hole" {
							vals[i] = m.get(v, strconv.Itoa(i))
						}
					}
				}
				if v.K == "object" {
					n := min(100000, max(0, int(m.get(v, "length").number())))
					m.charge(n * 64)
					vals = make([]value, n)
					for i := range vals {
						vals[i] = m.get(v, strconv.Itoa(i))
					}
				}
			}
			t.push(self)
			t.push(receiver)
			t.Stack = append(t.Stack, vals...)
			m.call(t, len(vals))
			return
		}
		if strings.HasPrefix(fun.S, "promise.") {
			key := fun.S[8:]
			if receiver.K != "promise" {
				desc := m.collectionDescription(receiver)
				if receiver.K == "host" {
					desc = "a namespace reference"
				}
				m.fail("TypeError", "Promise.prototype."+key+" called on incompatible receiver "+desc+".")
			}
			for _, fn := range args[:min(n, 2)] {
				if m.restrictedCallback(fn) {
					m.fail("TypeError", "Promise.prototype."+key+" cannot use this callable as a handler; wrap it in an arrow function, e.g. (value) => fn(value).")
				}
			}
			vals := slices.Clone(args)
			t.push(receiver)
			t.push(m.Heap[1].Props["__"+key])
			t.Stack = append(t.Stack, vals...)
			m.call(t, n)
			return
		}
		if strings.HasPrefix(fun.S, "generator.") {
			m.generatorCall(t, receiver, fun.S[10:], arg(args, 0))
			return
		}
		if fun.S == "resolve" || fun.S == "reject" {
			if !m.Heap[fun.R].Settled {
				m.settle(fun.R, arg(args, 0), fun.S == "reject")
			}
			t.push(value{})
			return
		}
		switch fun.S {
		case "array.push", "array.unshift", "array.splice", "array.fill":
			start, end := 0, len(args)
			if fun.S == "array.splice" {
				start = min(2, end)
			}
			if fun.S == "array.fill" {
				end = min(1, end)
			}
			for _, x := range args[start:end] {
				m.guardCycle(receiver, x, "A"+fun.S[1:])
			}
		}
		t.push(m.builtin(fun.S, receiver, args))
	case "host":
		if fun.R != 0 && !strings.Contains(fun.S, ".") {
			m.fail("TypeError", fun.S+" is not a function.")
		}
		if m.Options.AwaitHostPromises && fun.N == 0 {
			fun.N = 1
			items := m.array(args)
			t.push(value{})
			t.push(m.Heap[1].Props["__translateCall"])
			t.push(fun)
			t.push(items)
			m.call(t, 2)
			return
		}
		host, exists := m.hosts[fun.S]
		if !exists {
			p := m.alloc("promise")
			m.Heap[p.R].Result = m.exception("Error", "No function at "+fun.S+".", "NotFound")
			m.Deferred = append(m.Deferred, p.R)
			t.push(p)
			return
		}
		if m.Calls >= m.limits.MaxHostCalls {
			panic(ErrHostLimit)
		}
		m.Calls++
		promise := m.alloc("promise")
		// Freeze the host boundary before the script can mutate its arguments.
		m.checkHost(fun.S, args)
		copied := make([]any, n)
		for i, v := range args {
			if data, ok := m.typedHost(v); ok {
				copied[i] = data
			} else {
				copied[i] = m.export(v, 0)
			}
		}
		data, err := json.Marshal(copied)
		if err != nil {
			raise(err.Error())
		}
		m.charge(len(data))
		call := pending{fun.S, m.Calls, promise.R, data}
		m.Pending = append(m.Pending, call)
		m.dispatch(call)
		if host.Async {
			t.push(promise)
		} else {
			t.Wait = promise.R
		}
	case "closure":
		fn := m.Heap[fun.R]
		ins := m.instruction(fn.PC)
		depth := t.frame().Depth
		if fn.PC >= len(library) {
			depth++
		}
		if depth > m.limits.MaxCallDepth || len(t.Frames) > 5*m.limits.MaxCallDepth+64 {
			if m.limits.MaxCallDepth >= 10000 {
				m.fail("RangeError", "Maximum call stack size exceeded")
			}
			panic(ErrDepthLimit)
		}
		env := m.scope(fn.Parent)
		o := m.Heap[env]
		if ins.binding != "" {
			o.put(ins.binding, fun)
			o.Const = map[string]bool{ins.binding: true}
		}
		if !strings.HasSuffix(ins.name, "arrow") {
			o.put("this", receiver)
			if fn.Home.K != "" {
				o.put("super", value{K: "super", R: fn.Home.R})
			}
			if fn.PC < len(library) {
				o.put("arguments", m.array(args))
			} else {
				av := m.alloc("object")
				ao := m.Heap[av.R]
				ao.Class = "Arguments"
				ao.hidden("length", num(float64(len(args))))
				ao.hidden("Symbol.iterator", m.Heap[1].Props["__argumentValues"])
				for i, x := range args {
					ao.put(strconv.Itoa(i), x)
				}
				o.put("arguments", av)
			}
		}
		m.charge(len(ins.params) * 96)
		for i, k := range ins.params {
			if rest, ok := strings.CutPrefix(k, "..."); ok {
				o.put(rest, m.array(args[min(i, n):]))
			} else {
				o.put(k, arg(args, i))
			}
		}
		f := frame{Depth: depth, Function: fun.R, PC: fn.PC + 2, Env: env, Local: env, Base: start}
		if ins.name == "async" || ins.name == "asyncarrow" {
			p := m.alloc("promise")
			t.push(p)
			f.Base = 0
			child := &task{Frames: []frame{f}, Promise: p.R}
			if fn.PC < len(library) {
				for j := len(t.Frames) - 1; j >= 0; j-- {
					if t.Frames[j].PC > len(library) {
						child.Caller = t.Frames[j].PC
						break
					}
				}
				child.CallerFrames = slices.Clone(t.Frames[max(0, len(t.Frames)-10):])
			}
			m.Tasks = append([]*task{child}, m.Tasks...)
		} else {
			t.Frames = append(t.Frames, f)
		}
	default:
		m.fail("TypeError", m.callee(t)+" is not a function.")
	}
}

// ready promotes the first runnable task, preserving the order of the others.
func (m *machine) ready() bool {
	for i, t := range m.Tasks {
		if t.Wait == 0 || m.Heap[t.Wait].Settled {
			if i > 0 {
				copy(m.Tasks[1:i+1], m.Tasks[:i])
				m.Tasks[0] = t
			}
			return true
		}
	}
	if len(m.Deferred) > 0 {
		for _, id := range m.Deferred {
			m.settle(id, m.Heap[id].Result, true)
		}
		m.Deferred = nil
		return m.ready()
	}
	return false
}

func (m *machine) step() (err error) {
	t := m.Tasks[0]
	defer func() {
		if e := recover(); e != nil {
			if ex, ok := e.(thrown); ok {
				err = m.handle(t, ex.v)
			} else {
				panic(e)
			}
		}
	}()
	if t.Resume {
		t.Wait = 0
		return m.resumeGenerator(t)
	}
	if t.Wait != 0 {
		m.charge(1)
		p := m.Heap[t.Wait]
		t.Wait = 0
		if p.Rejected {
			return m.handle(t, p.Result)
		}
		if p.Result.K == "promise" && p.Result.R != 0 {
			t.Wait = p.Result.R
			return nil
		}
		t.push(p.Result)
	}
	if m.Instructions >= m.limits.MaxInstructions {
		return ErrInstructionLimit
	}
	m.Instructions++
	f := t.frame()
	ins := m.instruction(f.PC)
	f.PC++
	switch ins.op {
	case "literal":
		t.push(ins.literal)
	case "dup":
		t.push(t.top())
	case "pair":
		t.Stack = append(t.Stack, t.Stack[len(t.Stack)-2:]...)
	case "drop":
		t.pop()
	case "save":
		t.Saved = t.top()
	case "restore":
		t.pop()
		t.push(t.Saved)
	case "generatorStart":
		v := m.alloc("generator")
		saved := *f
		saved.Base = 0
		t.Frames = t.Frames[:len(t.Frames)-1]
		child := &task{Frames: []frame{saved}, Generator: v.R}
		m.Heap[v.R].PC = f.Function
		m.Heap[v.R].Generator = &generator{Task: child, Async: strings.HasPrefix(ins.name, "async")}
		t.push(v)
	case "local":
		f.Env = m.scope(f.Env)
		f.Local = f.Env
	case "declare":
		o := m.Heap[f.Local]
		if _, ok := o.Props[ins.name]; !ok {
			o.put(ins.name, value{})
		}
	case "fn":
		x := t.pop()
		if ins.binding != "iteration" && x.K == "closure" && m.Heap[x.R].Name == "" {
			m.Heap[x.R].Name = ins.name
		}
		m.Heap[f.Env].put(ins.name, x)
	case "scope":
		f.Env = m.scope(f.Env)
	case "leave":
		f.Env = m.Heap[f.Env].Parent
	case "clone":
		old := m.Heap[f.Env]
		f.Env = m.scope(old.Parent)
		env := m.Heap[f.Env]
		m.charge(len(old.Props) * 96)
		env.Props = maps.Clone(old.Props)
		env.Const = maps.Clone(old.Const)
	case "let", "const", "var":
		id := f.Env
		if ins.op == "var" {
			id = f.Local
		}
		o := m.Heap[id]
		if _, exists := o.Props[ins.name]; exists && (ins.op != "var" || o.Const[ins.name]) {
			raise("duplicate binding " + ins.name)
		}
		if ins.op == "const" {
			if o.Const == nil {
				o.Const = map[string]bool{}
			}
			o.Const[ins.name] = true
		}
		m.charge(96)
		x := t.pop()
		if ins.binding != "iteration" && x.K == "closure" && m.Heap[x.R].Name == "" {
			m.Heap[x.R].Name = ins.name
		}
		o.put(ins.name, x)
	case "load", "lookup", "store":
		o, v := m.find(f.Env, ins.name)
		if v.K == "uninitializedThis" {
			m.fail("ReferenceError", beforeSuper)
		}
		if v.K == "tdz" {
			m.fail("ReferenceError", "uninitialized binding "+ins.name)
		}
		if o == nil && ins.op != "lookup" {
			m.fail("ReferenceError", "Unknown identifier '"+ins.name+"'.")
		}
		if ins.op == "store" {
			if o == m.Heap[1] || o.Const[ins.name] {
				m.fail("TypeError", "Cannot assign to constant '"+ins.name+"'.")
			}
			o.Props[ins.name] = t.top()
		} else {
			t.push(v)
		}
	case "append", "extend":
		v := t.pop()
		dest := m.Heap[t.top().R]
		if ins.op == "append" {
			m.charge(64)
			dest.Items = append(dest.Items, v)
		} else {
			if v.K != "array" {
				m.fail("TypeError", "value is not iterable")
			}
			items := m.Heap[v.R].Items
			m.charge(len(items) * 64)
			dest.Items = append(dest.Items, items...)
		}
	case "merge":
		v, dest := t.pop(), t.pop()
		m.boundarySource(v, "Object spread")
		for _, k := range m.enumerableKeys(v) {
			m.set(dest, k, m.boundaryRead(v, k))
		}
		for _, k := range m.Heap[v.R].Keys {
			if metadataSymbolKey(k) && !m.Heap[v.R].Hidden[k] {
				m.set(dest, k, m.boundaryRead(v, k))
			}
		}
	case "objectRest":
		src := t.pop()
		dest := m.alloc("object")
		for _, k := range m.enumerableKeys(src) {
			if !slices.Contains(ins.params, k) {
				m.set(dest, k, m.boundaryRead(src, k))
			}
		}
		for _, k := range m.Heap[src.R].Keys {
			if metadataSymbolKey(k) && !m.Heap[src.R].Hidden[k] && !slices.Contains(ins.params, k) {
				m.set(dest, k, m.boundaryRead(src, k))
			}
		}
		t.push(dest)
	case "rest":
		v := t.pop()
		items := m.Heap[v.R].Items
		t.push(m.array(items[min(ins.arg, len(items)):]))
	case "spreadCall":
		args := m.Heap[t.pop().R].Items
		m.charge(len(args) * 64)
		t.Stack = append(t.Stack, args...)
		if ins.name == "new" {
			m.construct(t, len(args))
		} else {
			m.call(t, len(args))
		}
	case "unpair":
		v := t.pop()
		t.pop()
		t.pop()
		t.push(v)
	case "rotate":
		k, v, x := t.pop(), t.pop(), t.pop()
		t.push(v)
		t.push(k)
		t.push(x)
	case "template":
		if m.Templates == nil {
			m.Templates = map[int]value{}
		}
		site, ok := m.Templates[f.PC]
		if !ok {
			var raw, cooked []value
			for i := 0; i < len(ins.params); i += 2 {
				raw = append(raw, str(ins.params[i]))
				s := ins.params[i+1]
				var v value
				if s != "" {
					v = str(s[1:])
				}
				cooked = append(cooked, v)
			}
			site = m.array(cooked)
			o := m.Heap[site.R]
			o.hidden("raw", m.array(raw))
			o.Const = map[string]bool{"raw": true}
			m.Templates[f.PC] = site
		}
		t.push(site)
	case "unsupported":
		m.fail("SyntaxError", ins.name)
	case "class":
		base := t.pop()
		c := m.newClass(ins.name, base)
		m.Heap[c.R].PC = f.PC - 1
		t.push(c)
	case "constructor":
		fn := t.pop()
		m.classConstructor(t.top(), fn)
	case "methodDef":
		fn, k := t.pop(), t.pop()
		m.methodDef(t.top(), m.propertyKey(k), fn, ins)
	case "accessor":
		fn, k, v := t.pop(), t.pop(), t.pop()
		m.accessor(v, k.text(), fn, ins.name, false)
	case "field", "define":
		x, k, v := t.pop(), t.pop().text(), t.pop()
		if m.Heap[v.R].NonExtensible {
			m.fail("TypeError", "Cannot define property "+k+".")
		}
		if ins.binding != "iteration" && x.K == "closure" && m.Heap[x.R].Name == "" {
			fn := m.Heap[x.R]
			fn.Home = v
			fn.Name = k
		}
		m.set(v, k, x)
		if ins.op == "define" {
			t.push(x)
		}
	case "deleteSuper":
		m.fail("ReferenceError", "Cannot delete a super property.")
	case "object":
		t.push(m.alloc("object"))
	case "array":
		i := len(t.Stack) - ins.arg
		arr := m.array(t.Stack[i:])
		t.Stack = t.Stack[:i]
		t.push(arr)
	case "get", "method":
		k, v := t.pop(), t.pop()
		m.readProperty(t, v, m.memberKey(v, k), ins.op == "method")
	case "set":
		x, k, v := t.pop(), t.pop(), t.pop()
		m.writeProperty(t, v, m.propertyKey(k), x)
	case "optional", "optionalMethod":
		if t.top().nullish() {
			if ins.op == "optionalMethod" {
				t.pop()
			}
			t.pop()
			t.push(value{})
			f.PC = ins.arg
		}
	case "receiver":
		v := t.pop()
		t.push(value{})
		t.push(v)
	case "memberKey":
		k := t.pop()
		t.push(str(m.memberKey(t.top(), k)))
	case "destructure":
		m.boundarySource(t.top(), "Object destructuring")
	case "stringify":
		t.push(str(m.stringify(t.pop())))
	case "key":
		t.push(str(m.propertyKey(t.pop())))
	case "optionalDelete":
		if t.top().nullish() {
			t.pop()
			t.push(boolean(true))
			f.PC = ins.arg
		}
	case "deleteName":
		m.fail("TypeError", "Only data fields may be deleted.")
	case "delete":
		k, v := t.pop(), t.pop()
		m.deleteProperty(v, m.memberKey(v, k))
		t.push(boolean(true))
	case "inc":
		v := t.pop()
		if m.opaque(v) {
			m.invalid("'" + strings.Repeat(string(rune(ins.arg)), 2) + "' requires a data value.")
		}
		v = m.numericPrimitive(v)
		one := num(1)
		if v.K == "bigint" {
			one = value{K: "bigint", S: "1"}
		} else {
			v = num(v.number())
		}
		t.push(m.binary(string(rune(ins.arg)), v, one))
	case "unary":
		v := t.pop()
		if ins.name == "+" || ins.name == "-" || ins.name == "~" {
			if m.opaque(v) {
				m.invalid("Unary operators require data values.")
			}
			v = m.numericPrimitive(v)
			if v.K == "symbol" {
				m.fail("TypeError", "Cannot convert a symbol to a number.")
			}
		}
		if v.K == "bigint" {
			t.push(m.bigUnary(ins.name, v))
		} else {
			t.push(unary(ins.name, v))
		}
	case "binary":
		b, a := t.pop(), t.pop()
		t.push(m.binary(ins.name, a, b))
	case "jump":
		f.PC = ins.arg
	case "false":
		if !t.pop().truth() {
			f.PC = ins.arg
		}
	case "&&", "||", "??":
		v := t.top()
		if ins.op == "&&" && !v.truth() || ins.op == "||" && v.truth() || ins.op == "??" && !v.nullish() {
			f.PC = ins.arg
		} else {
			t.pop()
		}
	case "closure":
		v := m.alloc("closure")
		fn := m.Heap[v.R]
		fn.PC = f.PC - 1
		fn.Name = ins.binding
		fn.Parent = f.Env
		if strings.Contains(ins.name, "generator") {
			fn.put("prototype", m.alloc("object"))
		}
		t.push(v)
	case "new":
		m.construct(t, ins.arg)
	case "call":
		m.call(t, ins.arg)
	case "return":
		return m.transfer(t, completionRecord{Op: "return", Value: t.pop()})
	case "yield":
		if t.Generator == 0 {
			m.fail("SyntaxError", "yield outside generator")
		}
		t.Delegating = ins.name == "relay"
		return m.endGenerator(t, t.pop(), false, false)
	case "await":
		t.Resumed = true
		if v := t.top(); v.K == "object" && m.ownerOf(v, "then") != nil {
			then := m.boundaryRead(v, "then")
			if unary("typeof", then).S == "function" {
				d := m.builtin("Promise.withResolvers", value{}, nil)
				m.boundaryCall(then, v, m.get(d, "resolve"), m.get(d, "reject"))
				t.pop()
				t.push(m.get(d, "promise"))
			}
		}
		if t.top().K == "promise" {
			t.Wait = t.pop().R
		}
		m.Tasks = append(m.Tasks[1:], t)
	case "try", "finally":
		f.Handlers = append(f.Handlers, handler{ins.arg, f.Env, len(t.Stack), len(f.Pending), ins.op == "finally"})
	case "normal":
		f.Handlers = f.Handlers[:len(f.Handlers)-1]
		f.Pending = append(f.Pending, completionRecord{})
	case "closeError":
		v := t.pop()
		if f.Pending[len(f.Pending)-1].Op != "throw" {
			return m.handle(t, v)
		}
	case "complete":
		i := len(f.Pending) - 1
		r := f.Pending[i]
		f.Pending = f.Pending[:i]
		if r.Op != "" {
			return m.transfer(t, r)
		}
	case "branch":
		env := f.Env
		for range ins.leave {
			env = m.Heap[env].Parent
		}
		return m.transfer(t, completionRecord{Op: "jump", PC: ins.arg, Env: env, Keep: ins.keep})
	case "endtry":
		f.Handlers = f.Handlers[:len(f.Handlers)-1]
	case "throw":
		return m.handle(t, t.pop())
	default:
		return fmt.Errorf("unknown opcode %q", ins.op)
	}
	return nil
}
