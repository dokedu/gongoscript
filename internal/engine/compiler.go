package engine

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dokedu/gongoscript/internal/syntax"
)

type instruction struct {
	loop        *numericLoop
	start, end  int
	callee      string
	initializer bool
	op          opcode
	binding     string
	leave, keep int
	name        string
	arg         int
	literal     value
	params      []string
}

type compiler struct {
	pos, end        int
	initializer     bool
	handlers        int
	asyncGen, relay bool
	base            int
	code            []instruction
	loop            *loop
	depth, nesting  int
}

type loop struct {
	selection         bool
	parent            *loop
	handlers          int
	label             string
	block             bool
	depth             int
	breaks, continues []int
}

// Bytecode addresses span an immutable standard library and the user program.
var library = func() []instruction {
	root, err := syntax.Parse(preludeSource())
	if err != nil {
		panic(err)
	}
	c := new(compiler)
	c.gen(root)
	c.emit(opLocal)
	return c.code
}()

func (m *machine) instruction(pc int) instruction {
	return *m.instructionAt(pc)
}

func (m *machine) instructionAt(pc int) *instruction {
	if pc < len(library) {
		return &library[pc]
	}
	return &m.code[pc-len(library)]
}

func compile(source string) ([]instruction, error) {
	return compileAt(source, len(library))
}

func compileAt(source string, base int) (code []instruction, err error) {
	defer func() {
		if e := recover(); e != nil {
			if failure, ok := e.(*Failure); ok {
				err = failure
			} else {
				err = fmt.Errorf("compile: %v", e)
			}
		}
	}()
	root, e := syntax.Parse(source)
	if e != nil {
		return nil, e
	}
	c := &compiler{base: base, code: make([]instruction, 0, 32)}
	if len(root.Args) > 0 {
		last := root.Args[len(root.Args)-1]
		if last.Op == "drop" {
			last.Op = "return"
		}
	}
	c.hoist(root)
	c.gen(root)
	c.emit(opLiteral)
	c.emit(opReturn)
	planLoops(c.code, c.base)
	return c.code, nil
}

func (c *compiler) emit(op opcode) int {
	i := len(c.code)
	c.code = append(c.code, instruction{op: op, start: c.pos, end: c.end, initializer: c.initializer})
	return i
}

func (c *compiler) named(op opcode, name string) {
	i := c.emit(op)
	c.code[i].name = name
}
func (c *compiler) indexed(op opcode, n int) {
	i := c.emit(op)
	c.code[i].arg = n
}
func (c *compiler) constant(v value) {
	i := c.emit(opLiteral)
	c.code[i].literal = v
}
func (c *compiler) patch(i int) { c.code[i].arg = c.base + len(c.code) }
func (c *compiler) enter() {
	c.emit(opScope)
	c.depth++
}
func (c *compiler) leave() {
	c.emit(opLeave)
	c.depth--
}
func (c *compiler) iterate(label string, test, body, update func()) {
	parent := c.loop
	l := &loop{depth: c.depth, handlers: c.handlers, label: label, parent: parent}
	c.loop = l
	start := c.base + len(c.code)
	test()
	end := c.emit(opFalse)
	body()
	for _, i := range l.continues {
		c.patch(i)
	}
	update()
	c.indexed(opJump, start)
	c.patch(end)
	for _, i := range l.breaks {
		c.patch(i)
	}
	c.loop = parent
}

func (c *compiler) assign(left, right *syntax.Node, op string, post bool) {
	if (left.Op == "array" || left.Op == "object") && op == "=" {
		c.gen(right)
		c.emit(opDup)
		c.bind(left, "store")
		return
	}
	if left.Op != "load" && left.Op != "get" {
		panic("invalid assignment")
	}
	member := left.Op == "get"
	if member {
		c.gen(left.Args[0])
		c.gen(left.Args[1])
		c.emit(opMemberKey)
	}
	if member && (op == "??=" || op == "||=" || op == "&&=") {
		c.emit(opPair)
		c.emit(opGet)
		j := c.emit(syntaxOpcode(op[:2]))
		c.gen(right)
		c.emit(opSet)
		end := c.emit(opJump)
		c.patch(j)
		c.emit(opUnpair)
		c.patch(end)
		return
	}
	if (op == "??=" || op == "||=" || op == "&&=") && !member {
		c.gen(left)
		j := c.emit(syntaxOpcode(op[:2]))
		c.gen(right)
		c.named(opStore, left.Name)
		c.patch(j)
		return
	}
	if op != "=" {
		if member {
			c.emit(opPair)
			c.emit(opGet)
		} else {
			c.gen(left)
		}
		if post {
			c.emit(opSave)
		}
		if right == nil {
			c.indexed(opInc, int(op[0]))
		} else {
			c.gen(right)
		}
		if right != nil {
			c.named(opBinary, strings.TrimSuffix(op, "="))
		}
	} else {
		c.gen(right)
	}
	if member {
		c.emit(opSet)
	} else {
		c.named(opStore, left.Name)
	}
	if post {
		c.emit(opRestore)
	}
}

func (c *compiler) gen(n *syntax.Node) {
	if n == nil {
		c.emit(opLiteral)
		return
	}
	c.nesting++
	if c.nesting > 1024 {
		panic("expression nesting limit")
	}
	defer func() { c.nesting-- }()
	pos, end := c.pos, c.end
	c.pos, c.end = n.Start, n.End
	defer func() { c.pos, c.end = pos, end }()
	a := n.Args
	switch n.Op {
	case "interpolation":
		c.gen(a[0])
		c.emit(opStringify)
	case "template":
		j := c.emit(opTemplate)
		for _, s := range a {
			c.code[j].params = append(c.code[j].params, s.Name)
			if len(s.Args) > 0 {
				c.code[j].params = append(c.code[j].params, "+"+s.Args[0].Name)
			} else {
				c.code[j].params = append(c.code[j].params, "")
			}
		}
	case "parameter":
		c.gen(a[0])
		if len(a) > 1 {
			c.emit(opDup)
			c.emit(opLiteral)
			c.named(opBinary, "===")
			j := c.emit(opFalse)
			c.emit(opDrop)
			c.gen(a[1])
			c.patch(j)
		}
		c.named(opFn, n.Name)
	case "unsupported":
		c.named(opUnsupported, n.Name)
	case "class":
		c.gen(a[0])
		c.named(opClass, n.Name)
		c.enter()
		c.emit(opDup)
		c.named(opConst, "this")
		if n.Name != "" {
			c.emit(opDup)
			c.named(opConst, n.Name)
		}
		for _, member := range a[1:] {
			switch member.Op {
			case "constructor":
				c.gen(member.Args[0])
				c.emit(opConstructor)
			case "method":
				c.gen(member.Args[0])
				c.gen(member.Args[1])
				j := c.emit(opMethodDef)
				c.code[j].name = member.Name
				c.code[j].binding = member.Label
			default:
				c.gen(member)
			}
		}
		c.leave()
	case "field":
		old := c.initializer
		c.initializer = n.Label != "static"
		defer func() { c.initializer = old }()
		c.named(opLoad, "this")
		c.gen(a[0])
		c.gen(a[1])
		c.emit(opField)
	case "bind":
		c.gen(a[1])
		c.bind(a[0], n.Name)
	case "hole":
		c.constant(value{K: "hole"})
	case "bigint":
		c.constant(value{K: "bigint", S: n.Name})
	case "sequence":
		c.gen(a[0])
		c.emit(opDrop)
		c.gen(a[1])
	case "yield":
		if n.Name == "delegate" {
			c.emit(opLiteral)
			c.named(opLoad, "__delegate")
			c.gen(a[0])
			c.constant(boolean(c.asyncGen))
			c.indexed(opCall, 2)
			return
		}
		c.gen(a[0])
		if c.asyncGen {
			c.emit(opAwait)
		}
		if c.relay {
			c.named(opYield, "relay")
		} else {
			c.emit(opYield)
		}
	case "list":
		for _, s := range a {
			if s.Op == "let" && len(s.Args) > 0 && s.Args[0].Op == "class" {
				c.constant(value{K: "tdz"})
				c.named(opFn, s.Name)
			}
		}
		for _, s := range a {
			if s.Op == "function" {
				old := c.relay
				c.relay = s.Name == "__delegate"
				c.gen(s.Args[0])
				c.relay = old
				c.named(opFn, s.Name)
			}
		}
		for _, s := range a {
			if s.Op != "function" {
				c.gen(s)
			}
		}
	case "block":
		if n.Label == "" && !hasBindings(a[0]) {
			c.gen(a[0])
			return
		}
		if n.Label != "" {
			l := &loop{label: n.Label, depth: c.depth, parent: c.loop, handlers: c.handlers, block: true}
			c.loop = l
			defer func() {
				for _, j := range l.breaks {
					c.patch(j)
				}
				c.loop = l.parent
			}()
		}
		c.enter()
		c.gen(a[0])
		c.leave()
	case "let", "var", "const":
		if len(a) > 0 && a[0].Op == "class" && n.Op == "let" {
			c.gen(a[0])
			c.named(opFn, n.Name)
			return
		}
		if n.Op == "var" && len(a) == 0 {
			c.named(opDeclare, n.Name)
			return
		}
		if len(a) > 0 {
			c.gen(a[0])
		} else {
			c.emit(opLiteral)
		}
		c.named(syntaxOpcode(n.Op), n.Name)
	case "load":
		c.named(opLoad, n.Name)
	case "number":
		v, _ := strconv.ParseFloat(n.Name, 64)
		c.constant(num(v))
	case "string":
		c.constant(str(n.Name))
	case "return", "drop", "throw":
		c.gen(a[0])
		if n.Op == "return" && c.asyncGen {
			c.emit(opAwait)
		}
		c.emit(syntaxOpcode(n.Op))
	case "if", "cond":
		c.gen(a[0])
		alt := c.emit(opFalse)
		c.gen(a[1])
		end := c.emit(opJump)
		c.patch(alt)
		if len(a) > 2 {
			c.gen(a[2])
		}
		c.patch(end)
	case "switch":
		c.switchStmt(n)
	case "do":
		l := &loop{depth: c.depth, handlers: c.handlers, parent: c.loop, label: n.Label}
		c.loop = l
		start := c.base + len(c.code)
		c.gen(a[0])
		for _, i := range l.continues {
			c.patch(i)
		}
		c.gen(a[1])
		c.named(opUnary, "!")
		c.indexed(opFalse, start)
		for _, i := range l.breaks {
			c.patch(i)
		}
		c.loop = l.parent
	case "while":
		c.iterate(n.Label, func() { c.gen(a[0]) }, func() { c.gen(a[1]) }, func() {})
	case "for":
		c.enter()
		if a[0] != nil {
			c.gen(a[0])
			if captures(n) {
				c.emit(opClone)
			}
		}
		c.iterate(n.Label, func() {
			if a[1] == nil {
				c.constant(boolean(true))
			} else {
				c.gen(a[1])
			}
		}, func() { c.gen(a[3]) }, func() {
			if captures(n) {
				c.emit(opClone)
			}
			if a[2] != nil {
				c.gen(a[2])
			}
		})
		c.leave()
	case "of":
		c.forOf(n)
	case "break", "continue":
		l := c.loop
		for l != nil && (n.Label != "" && n.Label != l.label || n.Label == "" && (l.block || l.selection && n.Op == "continue")) {
			l = l.parent
		}
		if l == nil || l.block && n.Op == "continue" {
			panic(&Failure{"ParseError", "invalid branch"})
		}
		j := c.emit(opBranch)
		c.code[j].leave = c.depth - l.depth
		c.code[j].keep = l.handlers
		if n.Op == "break" {
			l.breaks = append(l.breaks, j)
		} else {
			l.continues = append(l.continues, j)
		}
	case "finally":
		h := c.emit(opFinally)
		c.handlers++
		c.gen(a[0])
		c.handlers--
		c.emit(opNormal)
		c.patch(h)
		c.gen(a[1])
		c.emit(opComplete)
	case "try":
		handler := c.emit(opTry)
		c.handlers++
		c.gen(a[0])
		c.handlers--
		c.emit(opEndtry)
		end := c.emit(opJump)
		c.patch(handler)
		c.enter()
		c.named(opLet, n.Name)
		c.gen(a[1])
		c.leave()
		c.patch(end)
	case "closure":
		i := c.emit(opClosure)
		c.code[i].binding = n.Label
		c.code[i].params = n.Params
		c.code[i].name = n.Name
		skip := c.emit(opJump)
		handlers, async := c.handlers, c.asyncGen
		c.handlers = 0
		c.asyncGen = n.Name == "asyncgenerator"
		outer, depth := c.loop, c.depth
		c.loop = nil
		c.depth = 0
		if len(a) > 1 {
			for _, param := range a[1].Args {
				if param.Op == "parameter" {
					c.constant(value{K: "tdz"})
					c.named(opFn, param.Name)
				}
			}
			c.gen(a[1])
			c.emit(opLocal)
		}
		if strings.Contains(n.Name, "generator") {
			c.named(opGeneratorStart, n.Name)
		}
		c.hoist(a[0])
		c.gen(a[0])
		c.emit(opLiteral)
		c.emit(opReturn)
		c.patch(skip)
		c.loop = outer
		c.depth = depth
		c.handlers = handlers
		c.asyncGen = async
	case "binary":
		op := n.Name
		if syntax.IsAssignment(op) {
			c.assign(a[0], a[1], op, false)
			return
		}
		c.gen(a[0])
		switch op {
		case "&&", "||", "??":
			j := c.emit(syntaxOpcode(op))
			c.gen(a[1])
			c.patch(j)
		default:
			c.gen(a[1])
			c.named(opBinary, op)
		}
	case "unary", "post":
		if n.Name == "delete" {
			if a[0].Op == "load" && a[0].Name != "null" && a[0].Name != "true" && a[0].Name != "false" {
				c.emit(opDeleteName)
				return
			}
			if a[0].Op == "optional" {
				c.gen(a[0].Args[0])
				j := c.emit(opOptionalDelete)
				c.gen(a[0].Args[1])
				c.emit(opDelete)
				c.patch(j)
				return
			}
			if a[0].Op == "get" {
				c.gen(a[0].Args[0])
				c.gen(a[0].Args[1])
				if a[0].Args[0].Name == "super" {
					c.emit(opDeleteSuper)
				} else {
					c.emit(opDelete)
				}
			} else {
				c.gen(a[0])
				c.emit(opDrop)
				c.constant(boolean(true))
			}
			return
		}
		op := n.Name
		if op == "++" || op == "--" {
			c.assign(a[0], nil, op, n.Op == "post")
			return
		}
		if a[0].Op == "load" && op == "typeof" {
			c.named(opLookup, a[0].Name)
		} else {
			c.gen(a[0])
		}
		if op == "await" {
			c.emit(opAwait)
		} else {
			c.named(opUnary, op)
		}
	case "optional", "optionalCall":
		c.chain(n)
	case "get":
		if c.chain(n) {
			return
		}
		c.gen(a[0])
		c.gen(a[1])
		c.emit(opGet)
	case "new", "call":
		if n.Op == "call" && c.chain(n) {
			return
		}
		if a[0].Op == "get" {
			c.gen(a[0].Args[0])
			c.gen(a[0].Args[1])
			c.emit(opMethod)
		} else {
			c.emit(opLiteral)
			c.gen(a[0])
		}
		if c.elements(a[1:]) {
			c.named(opSpreadCall, n.Op)
		} else {
			c.indexed(syntaxOpcode(n.Op), len(a)-1)
		}
		if len(a) < 2 || a[1].Op != "template" {
			c.code[len(c.code)-1].callee = calleeName(a[0])
		}
	case "array":
		if !c.elements(a) {
			c.indexed(opArray, len(a))
		}
	case "object":
		c.indexed(opObject, len(a)/2)
		for i := 0; i < len(a); i += 2 {
			c.emit(opDup)
			if a[i] == nil {
				c.gen(a[i+1])
				c.emit(opMerge)
				continue
			}
			c.gen(a[i])
			c.emit(opKey)
			if a[i+1].Op == "getter" || a[i+1].Op == "setter" {
				c.gen(a[i+1].Args[0])
				c.named(opAccessor, a[i+1].Op)
				continue
			}
			c.gen(a[i+1])
			c.emit(opDefine)
			c.emit(opDrop)
		}
	default:
		panic("unsupported syntax: " + n.Op)
	}
}
func (c *compiler) bind(n *syntax.Node, kind string) {
	switch n.Op {
	case "get":
		if n.Args[0].Name == "super" {
			c.named(opUnsupported, "Destructuring into super.x is not supported.")
			return
		}
		c.gen(n.Args[0])
		c.gen(n.Args[1])
		c.emit(opRotate)
		c.emit(opSet)
		c.emit(opDrop)
	case "load":
		c.named(syntaxOpcode(kind), n.Name)
		if kind == "store" {
			c.emit(opDrop)
		}
	case "array":
		c.arrayPattern(n, kind)
	case "object":
		c.emit(opDestructure)
		for i := 0; i < len(n.Args); i++ {
			target := n.Args[i]
			if target != nil && target.Op == "hole" {
				continue
			}
			c.emit(opDup)
			if n.Op == "object" {
				if target == nil {
					j := c.emit(opObjectRest)
					for p := 0; p < i; p += 2 {
						c.code[j].params = append(c.code[j].params, n.Args[p].Name)
					}
				} else {
					c.gen(target)
					c.emit(opGet)
				}
				i++
				target = n.Args[i]
			} else if target.Op == "spread" {
				c.indexed(opRest, i)
				target = target.Args[0]
			} else {
				c.constant(num(float64(i)))
				c.emit(opGet)
			}
			c.bind(target, kind)
		}
		c.emit(opDrop)
	case "binary":
		if n.Name != "=" {
			panic("invalid binding pattern")
		}
		c.emit(opDup)
		c.emit(opLiteral)
		c.named(opBinary, "===")
		j := c.emit(opFalse)
		c.emit(opDrop)
		c.gen(n.Args[1])
		c.patch(j)
		c.bind(n.Args[0], kind)
	default:
		if n.Op == "get" && n.Args[0].Name == "super" {
			c.named(opUnsupported, "Destructuring into super.x is not supported.")
			return
		}
		panic("unsupported binding " + n.Op)
	}
}
func (c *compiler) elements(args []*syntax.Node) bool {
	spread := false
	for _, arg := range args {
		if arg.Op == "spread" {
			spread = true
		}
	}
	if !spread {
		for _, arg := range args {
			c.gen(arg)
		}
		return false
	}
	c.indexed(opArray, 0)
	for _, arg := range args {
		if arg.Op == "spread" {
			c.emit(opLiteral)
			c.named(opLoad, "__collect")
			c.gen(arg.Args[0])
			c.indexed(opCall, 1)
			c.emit(opExtend)
		} else {
			c.gen(arg)
			c.emit(opAppend)
		}
	}
	return true
}

func (c *compiler) forOf(n *syntax.Node) {
	a := n.Args
	async := n.Name == "await"
	read, close := "__read", "__close"
	if async {
		read = "__asyncRead"
		close = "__asyncClose"
	}
	c.enter()
	c.emit(opLiteral)
	c.named(opLoad, "__iterator")
	if a[0].Op == "let" || a[0].Op == "const" {
		if target := a[0].Args[0]; target.Op == "load" {
			c.constant(value{K: "tdz"})
			c.named(opLet, target.Name)
		}
	}
	c.gen(a[1])
	c.constant(boolean(async))
	c.indexed(opCall, 2)
	c.named(opConst, "#iter")
	c.emit(opLiteral)
	c.named(opLet, "#result")
	call := func(name string) {
		c.emit(opLiteral)
		c.named(opLoad, name)
		c.named(opLoad, "#iter")
		c.indexed(opCall, 1)
		if async {
			c.emit(opAwait)
		}
	}
	h := c.emit(opFinally)
	c.handlers++
	c.iterate(n.Label, func() {
		if async {
			c.emit(opLiteral)
			c.named(opLoad, "__result")
		}
		call(read)
		if async {
			c.indexed(opCall, 1)
		}
		c.named(opStore, "#result")
		c.constant(str("done"))
		c.emit(opGet)
		c.named(opUnary, "!")
	}, func() {
		c.named(opLoad, "#iter")
		c.constant(str("active"))
		c.constant(boolean(true))
		c.emit(opSet)
		c.emit(opDrop)
		c.enter()
		c.named(opLoad, "#result")
		c.constant(str("value"))
		c.emit(opGet)
		c.bind(a[0].Args[0], a[0].Op)
		c.code[len(c.code)-1].binding = "iteration"
		c.gen(a[2])
		c.leave()
	}, func() {})
	c.handlers--
	c.emit(opNormal)
	c.patch(h)
	c.named(opLoad, "#iter")
	c.constant(str("active"))
	c.emit(opGet)
	skip := c.emit(opFalse)
	catch := c.emit(opTry)
	call(close)
	c.emit(opDrop)
	c.emit(opEndtry)
	end := c.emit(opJump)
	c.patch(catch)
	c.emit(opCloseError)
	c.patch(end)
	c.patch(skip)
	c.emit(opComplete)
	c.leave()
}
func (c *compiler) hoist(n *syntax.Node) {
	if n == nil || n.Op == "closure" || n.Op == "function" {
		return
	}
	if n.Op == "var" && n.Name != "" {
		c.named(opDeclare, n.Name)
	}
	for _, x := range n.Args {
		c.hoist(x)
	}
}

func (c *compiler) switchStmt(n *syntax.Node) {
	c.gen(n.Args[0])
	c.enter()
	c.named(opConst, "#switch")
	l := &loop{label: n.Label, depth: c.depth, handlers: c.handlers, parent: c.loop, selection: true}
	c.loop = l
	var labels []int
	def := -1
	for i, cl := range n.Args[1:] {
		for _, fn := range cl.Args[1:] {
			if fn.Op == "function" {
				c.gen(fn.Args[0])
				c.named(opFn, fn.Name)
			}
		}
		if cl.Args[0] == nil {
			def = i
		}
	}
	for _, cl := range n.Args[1:] {
		if cl.Args[0] == nil {
			labels = append(labels, -1)
			continue
		}
		c.named(opLoad, "#switch")
		c.gen(cl.Args[0])
		c.named(opBinary, "!==")
		labels = append(labels, c.emit(opFalse))
	}
	fallback := c.emit(opJump)
	for i, cl := range n.Args[1:] {
		if i == def {
			c.patch(fallback)
		} else {
			c.patch(labels[i])
		}
		for _, s := range cl.Args[1:] {
			if s.Op != "function" {
				c.gen(s)
			}
		}
	}
	if def < 0 {
		c.patch(fallback)
	}
	for _, j := range l.breaks {
		c.patch(j)
	}
	c.loop = l.parent
	c.leave()
}
func (c *compiler) arrayPattern(n *syntax.Node, kind string) {
	key := fmt.Sprintf("#pattern%d", len(c.code))
	c.named(opFn, key)
	c.emit(opLiteral)
	c.named(opLoad, "__iterator")
	c.named(opLoad, key)
	c.constant(boolean(false))
	c.indexed(opCall, 2)
	c.named(opFn, key)
	h := c.emit(opFinally)
	c.handlers++
	for _, node := range n.Args {
		c.emit(opLiteral)
		c.named(opLoad, "__takeItem")
		c.named(opLoad, key)
		rest := node.Op == "spread"
		c.constant(boolean(rest))
		c.indexed(opCall, 2)
		if node.Op == "hole" {
			c.emit(opDrop)
			continue
		}
		if rest {
			node = node.Args[0]
		}
		c.bind(node, kind)
	}
	c.handlers--
	c.emit(opNormal)
	c.patch(h)
	trap := c.emit(opTry)
	c.emit(opLiteral)
	c.named(opLoad, "__close")
	c.named(opLoad, key)
	c.indexed(opCall, 1)
	c.emit(opDrop)
	c.emit(opEndtry)
	end := c.emit(opJump)
	c.patch(trap)
	c.emit(opCloseError)
	c.patch(end)
	c.emit(opComplete)
}
func captures(n *syntax.Node) bool {
	if n == nil {
		return false
	}
	if n.Op == "closure" {
		return true
	}
	for _, child := range n.Args {
		if captures(child) {
			return true
		}
	}
	return false
}
func hasBindings(n *syntax.Node) bool {
	switch n.Op {
	case "let", "const", "function", "bind", "class":
		return true
	case "list":
		for _, child := range n.Args {
			if hasBindings(child) {
				return true
			}
		}
	}
	return false
}

func calleeName(n *syntax.Node) string {
	if n.Op == "load" && n.Name != "this" && n.Name != "super" {
		return n.Name
	}
	if n.Op == "get" || n.Op == "optional" {
		if prefix := calleeName(n.Args[0]); prefix != "" && n.Args[1].Op == "string" {
			return prefix + "." + n.Args[1].Name
		}
	}
	return ""
}

// Short circuit the remainder of an optional chain, preserving the receiver
// when an optional call follows a property reference.
func (c *compiler) chain(n *syntax.Node) bool {
	var links []*syntax.Node
	optional := false
	for n.Op == "get" || n.Op == "optional" || n.Op == "call" || n.Op == "optionalCall" {
		links = append(links, n)
		optional = optional || n.Op == "optional" || n.Op == "optionalCall"
		n = n.Args[0]
		if n.Grouped {
			break
		}
	}
	if !optional {
		return false
	}
	c.gen(n)
	var exit []int
	method := false
	for i := len(links) - 1; i >= 0; i-- {
		link := links[i]
		if link.Op == "optional" || link.Op == "optionalCall" {
			op := opOptional
			if method {
				op = opOptionalMethod
			}
			exit = append(exit, c.emit(op))
		}
		if link.Op == "get" || link.Op == "optional" {
			c.gen(link.Args[1])
			method = i > 0 && (links[i-1].Op == "call" || links[i-1].Op == "optionalCall")
			if method {
				c.emit(opMethod)
			} else {
				c.emit(opGet)
			}
		} else {
			if !method {
				c.emit(opReceiver)
			}
			if c.elements(link.Args[1:]) {
				c.named(opSpreadCall, "call")
			} else {
				c.indexed(opCall, len(link.Args)-1)
			}
			c.code[len(c.code)-1].callee = calleeName(link.Args[0])
			method = false
		}
	}
	for _, j := range exit {
		c.patch(j)
	}
	return true
}
