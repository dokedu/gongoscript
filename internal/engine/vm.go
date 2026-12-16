package engine

import (
	"encoding/json"

	"fmt"
	"slices"
	"strconv"
	"strings"
)

// state contains everything required to continue execution. Only the VM owner mutates it.
type state struct {
	Session                        *sessionState
	Workflow                       *workflowState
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
	Instance                    int
	Derived, SuperCall, Recycle bool
	Override                    *value
	Depth                       int
	Function                    int
	PC, Env, Base, Local        int
	Handlers                    []handler
	Pending                     []completionRecord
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
	image     *bootstrapImage
	arena     objectArena
	keyTail   []string
	freeScope int
	direct    bool
	code      []instruction
	cellEnds  []int
	limits    Limits
	dispatch  func(pending, Host)
	hosts     map[string]Host
	done      bool
	result    value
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
		t.push(o.Bound.Receiver)
		t.push(o.Bound.Target)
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
				o.Bound = &boundFunction{Target: receiver, Receiver: arg(args, 0)}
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
		if fun.hostRoot() {
			m.fail("TypeError", fun.S+" is not a function.")
		}
		if m.Options.AwaitHostPromises && fun.N <= 0 {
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
		m.countCall()
		call := pending{Name: fun.S}
		if host.Namespace != nil {
			host, call = m.namespaceCall(fun, host)
		}
		promise := m.alloc("promise")
		// Freeze the host boundary before the script can mutate its arguments.
		m.checkHost(call.Name, args)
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
		call.ID, call.Promise, call.Args = m.Calls, promise.R, data
		call.Idempotent, call.Async = host.Idempotent, host.Async
		m.Pending = append(m.Pending, call)
		m.dispatch(call, host)
		if host.Async {
			t.push(promise)
		} else {
			t.Wait = promise.R
		}
	case "closure":
		fn := m.Heap[fun.R]
		ins := m.instructionAt(fn.PC)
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
		env := m.callScope(fn.Parent)
		o := m.Heap[env]
		o.initCallBindings(fn, ins)
		if ins.binding != "" {
			o.bind(ins.binding, fun)
			o.Const = map[string]bool{ins.binding: true}
		}
		if !strings.HasSuffix(ins.name, "arrow") {
			o.bind("this", receiver)
			if fn.Home != 0 {
				o.bind("super", value{K: "super", R: fn.Home})
			}
			if fn.PC < len(library) {
				o.bind("arguments", m.array(args))
			} else {
				av := m.alloc("object")
				ao := m.Heap[av.R]
				ao.Class = "Arguments"
				ao.Keys = m.reserveKeys(2 + len(args))
				ao.hidden("length", num(float64(len(args))))
				ao.hidden("Symbol.iterator", m.Heap[1].Props["__argumentValues"])
				for i, x := range args {
					ao.put(strconv.Itoa(i), x)
				}
				o.bind("arguments", av)
			}
		}
		m.charge(len(ins.params) * 96)
		for i, k := range ins.params {
			if rest, ok := strings.CutPrefix(k, "..."); ok {
				o.bind(rest, m.array(args[min(i, n):]))
			} else {
				o.bind(k, arg(args, i))
			}
		}
		f := frame{Recycle: ins.name == "arrow", Depth: depth, Function: fun.R, PC: fn.PC + 2, Env: env, Local: env, Base: start}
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

func (m *machine) step() error {
	return m.runBatch(nil, true)
}

// runBatch keeps one task under a single exception handler. Nested callbacks
// and bootstrap use step to retain their exact single-instruction boundary.
func (m *machine) runBatch(cancelled <-chan struct{}, single bool) (err error) {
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
	for {
		if m.Instructions >= m.limits.MaxInstructions {
			return ErrInstructionLimit
		}
		m.Instructions++
		f := t.frame()
		ins := m.instructionAt(f.PC)
		f.PC++
		switch ins.op {
		case opLiteral:
			t.push(ins.literal)
		case opDup:
			t.push(t.top())
		case opPair:
			t.Stack = append(t.Stack, t.Stack[len(t.Stack)-2:]...)
		case opDrop:
			t.pop()
		case opSave:
			t.Saved = t.top()
		case opRestore:
			t.pop()
			t.push(t.Saved)
		case opGeneratorStart:
			v := m.alloc("generator")
			saved := *f
			saved.Base = 0
			t.Frames = t.Frames[:len(t.Frames)-1]
			child := &task{Frames: []frame{saved}, Generator: v.R}
			m.Heap[v.R].PC = f.Function
			m.Heap[v.R].Generator = &generator{Task: child, Async: strings.HasPrefix(ins.name, "async")}
			t.push(v)
		case opLocal:
			f.Recycle = false
			f.Env = m.scope(f.Env)
			f.Local = f.Env
		case opDeclare:
			o := m.Heap[f.Local]
			if !o.hasBinding(ins.name) {
				o.bind(ins.name, value{})
			}
		case opFn:
			if m.Session != nil && f.Env == m.Session.Env && m.Heap[f.Env].Const[ins.name] {
				raise("duplicate binding " + ins.name)
			}
			x := t.pop()
			if ins.binding != "iteration" && x.K == "closure" && m.Heap[x.R].Name == "" {
				m.Heap[x.R].Name = ins.name
			}
			m.Heap[f.Env].bind(ins.name, x)
		case opScope:
			f.Env = m.scope(f.Env)
		case opLeave:
			f.Env = m.Heap[f.Env].Parent
		case opClone:
			f.Env = m.cloneScope(m.Heap[f.Env])
		case opLet, opConst, opVar:
			id := f.Env
			if ins.op == opVar {
				id = f.Local
			}
			o := m.Heap[id]
			if o.hasBinding(ins.name) && (ins.op != opVar || o.Const[ins.name]) {
				raise("duplicate binding " + ins.name)
			}
			if ins.op == opConst {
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
			o.bind(ins.name, x)
		case opLoad, opLookup, opStore:
			o, v, slot := m.resolve(f.Env, ins.name)
			if v.K == "uninitializedThis" {
				m.fail("ReferenceError", beforeSuper)
			}
			if v.K == "tdz" {
				m.fail("ReferenceError", "uninitialized binding "+ins.name)
			}
			if o == nil && ins.op != opLookup {
				m.fail("ReferenceError", "Unknown identifier '"+ins.name+"'.")
			}
			if ins.op == opStore {
				if o == m.Heap[1] || o.Const[ins.name] {
					m.fail("TypeError", "Cannot assign to constant '"+ins.name+"'.")
				}
				if slot >= 0 {
					o.Items[slot] = t.top()
				} else {
					o.Props[ins.name] = t.top()
				}
			} else {
				t.push(v)
			}
		case opAppend, opExtend:
			v := t.pop()
			dest := m.Heap[t.top().R]
			if ins.op == opAppend {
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
		case opMerge:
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
		case opObjectRest:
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
		case opRest:
			v := t.pop()
			items := m.Heap[v.R].Items
			t.push(m.array(items[min(ins.arg, len(items)):]))
		case opSpreadCall:
			args := m.Heap[t.pop().R].Items
			m.charge(len(args) * 64)
			t.Stack = append(t.Stack, args...)
			if ins.name == "new" {
				m.construct(t, len(args))
			} else {
				m.call(t, len(args))
			}
		case opUnpair:
			v := t.pop()
			t.pop()
			t.pop()
			t.push(v)
		case opRotate:
			k, v, x := t.pop(), t.pop(), t.pop()
			t.push(v)
			t.push(k)
			t.push(x)
		case opTemplate:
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
		case opUnsupported:
			m.fail("SyntaxError", ins.name)
		case opClass:
			base := t.pop()
			c := m.newClass(ins.name, base)
			m.Heap[c.R].PC = f.PC - 1
			t.push(c)
		case opConstructor:
			fn := t.pop()
			m.classConstructor(t.top(), fn)
		case opMethodDef:
			fn, k := t.pop(), t.pop()
			m.methodDef(t.top(), m.propertyKey(k), fn, *ins)
		case opAccessor:
			fn, k, v := t.pop(), t.pop(), t.pop()
			m.accessor(v, k.text(), fn, ins.name, false)
		case opField, opDefine:
			x, k, v := t.pop(), t.pop().text(), t.pop()
			if m.Heap[v.R].NonExtensible {
				m.fail("TypeError", "Cannot define property "+k+".")
			}
			if ins.binding != "iteration" && x.K == "closure" && m.Heap[x.R].Name == "" {
				fn := m.Heap[x.R]
				fn.Home = v.R
				fn.Name = k
			}
			m.set(v, k, x)
			if ins.op == opDefine {
				t.push(x)
			}
		case opDeleteSuper:
			m.fail("ReferenceError", "Cannot delete a super property.")
		case opObject:
			v := m.alloc("object")
			m.Heap[v.R].Keys = m.reserveKeys(ins.arg)
			t.push(v)
		case opArray:
			i := len(t.Stack) - ins.arg
			arr := m.array(t.Stack[i:])
			t.Stack = t.Stack[:i]
			t.push(arr)
		case opGet, opMethod:
			k, v := t.pop(), t.pop()
			m.readProperty(t, v, m.memberKey(v, k), ins.op == opMethod)
		case opSet:
			x, k, v := t.pop(), t.pop(), t.pop()
			m.writeProperty(t, v, m.propertyKey(k), x)
		case opOptional, opOptionalMethod:
			if t.top().nullish() {
				if ins.op == opOptionalMethod {
					t.pop()
				}
				t.pop()
				t.push(value{})
				f.PC = ins.arg
			}
		case opReceiver:
			v := t.pop()
			t.push(value{})
			t.push(v)
		case opMemberKey:
			k := t.pop()
			t.push(str(m.memberKey(t.top(), k)))
		case opDestructure:
			m.boundarySource(t.top(), "Object destructuring")
		case opStringify:
			t.push(str(m.stringify(t.pop())))
		case opKey:
			t.push(str(m.propertyKey(t.pop())))
		case opOptionalDelete:
			if t.top().nullish() {
				t.pop()
				t.push(boolean(true))
				f.PC = ins.arg
			}
		case opDeleteName:
			m.fail("TypeError", "Only data fields may be deleted.")
		case opDelete:
			k, v := t.pop(), t.pop()
			m.deleteProperty(v, m.memberKey(v, k))
			t.push(boolean(true))
		case opInc:
			v := t.pop()
			if v.K == "number" {
				if ins.arg == '+' {
					v.N++
				} else {
					v.N--
				}
				t.push(v)
				break
			}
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
		case opUnary:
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
		case opBinary:
			b, a := t.pop(), t.pop()
			t.push(m.binary(ins.name, a, b))
		case opJump:
			f.PC = ins.arg
			if ins.loop != nil && !single && len(m.Pending) == 0 && m.Instructions%128 != 0 {
				budget := 128 - m.Instructions%128
				if m.direct {
					budget = 4096
				}
				ins.loop.run(m, t, f, min(budget, m.limits.MaxInstructions-m.Instructions))
			}
		case opFalse:
			if !t.pop().truth() {
				f.PC = ins.arg
			}
		case opAnd, opOr, opNullish:
			v := t.top()
			if ins.op == opAnd && !v.truth() || ins.op == opOr && v.truth() || ins.op == opNullish && !v.nullish() {
				f.PC = ins.arg
			} else {
				t.pop()
			}
		case opClosure:
			f.Recycle = false
			v := m.alloc("closure")
			fn := m.Heap[v.R]
			fn.PC = f.PC - 1
			fn.Name = ins.binding
			fn.Parent = f.Env
			if strings.Contains(ins.name, "generator") {
				fn.put("prototype", m.alloc("object"))
			}
			t.push(v)
		case opNew:
			m.construct(t, ins.arg)
		case opCall:
			m.call(t, ins.arg)
		case opReturn:
			return m.transfer(t, completionRecord{Op: "return", Value: t.pop()})
		case opYield:
			if t.Generator == 0 {
				m.fail("SyntaxError", "yield outside generator")
			}
			t.Delegating = ins.name == "relay"
			return m.endGenerator(t, t.pop(), false, false)
		case opAwait:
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
		case opTry, opFinally:
			f.Handlers = append(f.Handlers, handler{ins.arg, f.Env, len(t.Stack), len(f.Pending), ins.op == opFinally})
		case opNormal:
			f.Handlers = f.Handlers[:len(f.Handlers)-1]
			f.Pending = append(f.Pending, completionRecord{})
		case opCloseError:
			v := t.pop()
			if f.Pending[len(f.Pending)-1].Op != "throw" {
				return m.handle(t, v)
			}
		case opComplete:
			i := len(f.Pending) - 1
			r := f.Pending[i]
			f.Pending = f.Pending[:i]
			if r.Op != "" {
				return m.transfer(t, r)
			}
		case opBranch:
			env := f.Env
			for range ins.leave {
				env = m.Heap[env].Parent
			}
			return m.transfer(t, completionRecord{Op: "jump", PC: ins.arg, Env: env, Keep: ins.keep})
		case opEndtry:
			f.Handlers = f.Handlers[:len(f.Handlers)-1]
		case opThrow:
			return m.handle(t, t.pop())
		default:
			return fmt.Errorf("unknown opcode %d", ins.op)
		}
		// Poll suspension every 128 instructions, or every instruction while
		// a host completion may be ready. Calls can also switch the front task.
		if single || m.Instructions%128 == 0 || len(m.Pending) != 0 || t.Wait != 0 || m.Tasks[0] != t {
			return nil
		}
		select {
		case <-cancelled:
			return nil
		default:
		}
	}
}
