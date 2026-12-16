package engine

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dokedu/gongoscript/internal/syntax"
)

type instruction struct {
	start, end  int
	callee      string
	initializer bool
	binding     string
	leave, keep int
	op, name    string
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
	c.emit("local")
	return c.code
}()

func (m *machine) instruction(pc int) instruction {
	if pc < len(library) {
		return library[pc]
	}
	return m.code[pc-len(library)]
}

func compile(source string) (code []instruction, err error) {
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
	c := &compiler{base: len(library), code: make([]instruction, 0, 32)}
	if len(root.Args) > 0 {
		last := root.Args[len(root.Args)-1]
		if last.Op == "drop" {
			last.Op = "return"
		}
	}
	c.hoist(root)
	c.gen(root)
	c.emit("literal")
	c.emit("return")
	return c.code, nil
}

func (c *compiler) emit(op string) int {
	i := len(c.code)
	c.code = append(c.code, instruction{op: op, start: c.pos, end: c.end, initializer: c.initializer})
	return i
}

func (c *compiler) named(op, name string) {
	i := c.emit(op)
	c.code[i].name = name
}
func (c *compiler) indexed(op string, n int) {
	i := c.emit(op)
	c.code[i].arg = n
}
func (c *compiler) constant(v value) {
	i := c.emit("literal")
	c.code[i].literal = v
}
func (c *compiler) patch(i int) { c.code[i].arg = c.base + len(c.code) }
func (c *compiler) enter() {
	c.emit("scope")
	c.depth++
}
func (c *compiler) leave() {
	c.emit("leave")
	c.depth--
}
func (c *compiler) iterate(label string, test, body, update func()) {
	parent := c.loop
	l := &loop{depth: c.depth, handlers: c.handlers, label: label, parent: parent}
	c.loop = l
	start := c.base + len(c.code)
	test()
	end := c.emit("false")
	body()
	for _, i := range l.continues {
		c.patch(i)
	}
	update()
	c.indexed("jump", start)
	c.patch(end)
	for _, i := range l.breaks {
		c.patch(i)
	}
	c.loop = parent
}

func (c *compiler) assign(left, right *syntax.Node, op string, post bool) {
	if (left.Op == "array" || left.Op == "object") && op == "=" {
		c.gen(right)
		c.emit("dup")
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
		c.emit("memberKey")
	}
	if member && (op == "??=" || op == "||=" || op == "&&=") {
		c.emit("pair")
		c.emit("get")
		j := c.emit(op[:2])
		c.gen(right)
		c.emit("set")
		end := c.emit("jump")
		c.patch(j)
		c.emit("unpair")
		c.patch(end)
		return
	}
	if (op == "??=" || op == "||=" || op == "&&=") && !member {
		c.gen(left)
		j := c.emit(op[:2])
		c.gen(right)
		c.named("store", left.Name)
		c.patch(j)
		return
	}
	if op != "=" {
		if member {
			c.emit("pair")
			c.emit("get")
		} else {
			c.gen(left)
		}
		if post {
			c.emit("save")
		}
		if right == nil {
			c.indexed("inc", int(op[0]))
		} else {
			c.gen(right)
		}
		if right != nil {
			c.named("binary", strings.TrimSuffix(op, "="))
		}
	} else {
		c.gen(right)
	}
	if member {
		c.emit("set")
	} else {
		c.named("store", left.Name)
	}
	if post {
		c.emit("restore")
	}
}

func (c *compiler) gen(n *syntax.Node) {
	if n == nil {
		c.emit("literal")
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
		c.emit("stringify")
	case "template":
		j := c.emit("template")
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
			c.emit("dup")
			c.emit("literal")
			c.named("binary", "===")
			j := c.emit("false")
			c.emit("drop")
			c.gen(a[1])
			c.patch(j)
		}
		c.named("fn", n.Name)
	case "unsupported":
		c.named("unsupported", n.Name)
	case "class":
		c.gen(a[0])
		c.named("class", n.Name)
		c.enter()
		c.emit("dup")
		c.named("const", "this")
		if n.Name != "" {
			c.emit("dup")
			c.named("const", n.Name)
		}
		for _, member := range a[1:] {
			switch member.Op {
			case "constructor":
				c.gen(member.Args[0])
				c.emit("constructor")
			case "method":
				c.gen(member.Args[0])
				c.gen(member.Args[1])
				j := c.emit("methodDef")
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
		c.named("load", "this")
		c.gen(a[0])
		c.gen(a[1])
		c.emit("field")
	case "bind":
		c.gen(a[1])
		c.bind(a[0], n.Name)
	case "hole":
		c.constant(value{K: "hole"})
	case "bigint":
		c.constant(value{K: "bigint", S: n.Name})
	case "sequence":
		c.gen(a[0])
		c.emit("drop")
		c.gen(a[1])
	case "yield":
		if n.Name == "delegate" {
			c.emit("literal")
			c.named("load", "__delegate")
			c.gen(a[0])
			c.constant(boolean(c.asyncGen))
			c.indexed("call", 2)
			return
		}
		c.gen(a[0])
		if c.asyncGen {
			c.emit("await")
		}
		if c.relay {
			c.named("yield", "relay")
		} else {
			c.emit("yield")
		}
	case "list":
		for _, s := range a {
			if s.Op == "let" && len(s.Args) > 0 && s.Args[0].Op == "class" {
				c.constant(value{K: "tdz"})
				c.named("fn", s.Name)
			}
		}
		for _, s := range a {
			if s.Op == "function" {
				old := c.relay
				c.relay = s.Name == "__delegate"
				c.gen(s.Args[0])
				c.relay = old
				c.named("fn", s.Name)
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
			c.named("fn", n.Name)
			return
		}
		if n.Op == "var" && len(a) == 0 {
			c.named("declare", n.Name)
			return
		}
		if len(a) > 0 {
			c.gen(a[0])
		} else {
			c.emit("literal")
		}
		c.named(n.Op, n.Name)
	case "load":
		c.named("load", n.Name)
	case "number":
		v, _ := strconv.ParseFloat(n.Name, 64)
		c.constant(num(v))
	case "string":
		c.constant(str(n.Name))
	case "return", "drop", "throw":
		c.gen(a[0])
		if n.Op == "return" && c.asyncGen {
			c.emit("await")
		}
		c.emit(n.Op)
	case "if", "cond":
		c.gen(a[0])
		alt := c.emit("false")
		c.gen(a[1])
		end := c.emit("jump")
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
		c.named("unary", "!")
		c.indexed("false", start)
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
				c.emit("clone")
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
				c.emit("clone")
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
		j := c.emit("branch")
		c.code[j].leave = c.depth - l.depth
		c.code[j].keep = l.handlers
		if n.Op == "break" {
			l.breaks = append(l.breaks, j)
		} else {
			l.continues = append(l.continues, j)
		}
	case "finally":
		h := c.emit("finally")
		c.handlers++
		c.gen(a[0])
		c.handlers--
		c.emit("normal")
		c.patch(h)
		c.gen(a[1])
		c.emit("complete")
	case "try":
		handler := c.emit("try")
		c.handlers++
		c.gen(a[0])
		c.handlers--
		c.emit("endtry")
		end := c.emit("jump")
		c.patch(handler)
		c.enter()
		c.named("let", n.Name)
		c.gen(a[1])
		c.leave()
		c.patch(end)
	case "closure":
		i := c.emit("closure")
		c.code[i].binding = n.Label
		c.code[i].params = n.Params
		c.code[i].name = n.Name
		skip := c.emit("jump")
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
					c.named("fn", param.Name)
				}
			}
			c.gen(a[1])
			c.emit("local")
		}
		if strings.Contains(n.Name, "generator") {
			c.named("generatorStart", n.Name)
		}
		c.hoist(a[0])
		c.gen(a[0])
		c.emit("literal")
		c.emit("return")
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
			j := c.emit(op)
			c.gen(a[1])
			c.patch(j)
		default:
			c.gen(a[1])
			c.named("binary", op)
		}
	case "unary", "post":
		if n.Name == "delete" {
			if a[0].Op == "load" && a[0].Name != "null" && a[0].Name != "true" && a[0].Name != "false" {
				c.emit("deleteName")
				return
			}
			if a[0].Op == "optional" {
				c.gen(a[0].Args[0])
				j := c.emit("optionalDelete")
				c.gen(a[0].Args[1])
				c.emit("delete")
				c.patch(j)
				return
			}
			if a[0].Op == "get" {
				c.gen(a[0].Args[0])
				c.gen(a[0].Args[1])
				if a[0].Args[0].Name == "super" {
					c.emit("deleteSuper")
				} else {
					c.emit("delete")
				}
			} else {
				c.gen(a[0])
				c.emit("drop")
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
			c.named("lookup", a[0].Name)
		} else {
			c.gen(a[0])
		}
		if op == "await" {
			c.emit("await")
		} else {
			c.named("unary", op)
		}
	case "optional", "optionalCall":
		c.chain(n)
	case "get":
		if c.chain(n) {
			return
		}
		c.gen(a[0])
		c.gen(a[1])
		c.emit("get")
	case "new", "call":
		if n.Op == "call" && c.chain(n) {
			return
		}
		if a[0].Op == "get" {
			c.gen(a[0].Args[0])
			c.gen(a[0].Args[1])
			c.emit("method")
		} else {
			c.emit("literal")
			c.gen(a[0])
		}
		if c.elements(a[1:]) {
			c.named("spreadCall", n.Op)
		} else {
			c.indexed(n.Op, len(a)-1)
		}
		if len(a) < 2 || a[1].Op != "template" {
			c.code[len(c.code)-1].callee = calleeName(a[0])
		}
	case "array":
		if !c.elements(a) {
			c.indexed("array", len(a))
		}
	case "object":
		c.emit("object")
		for i := 0; i < len(a); i += 2 {
			c.emit("dup")
			if a[i] == nil {
				c.gen(a[i+1])
				c.emit("merge")
				continue
			}
			c.gen(a[i])
			c.emit("key")
			if a[i+1].Op == "getter" || a[i+1].Op == "setter" {
				c.gen(a[i+1].Args[0])
				c.named("accessor", a[i+1].Op)
				continue
			}
			c.gen(a[i+1])
			c.emit("define")
			c.emit("drop")
		}
	default:
		panic("unsupported syntax: " + n.Op)
	}
}
func (c *compiler) bind(n *syntax.Node, kind string) {
	switch n.Op {
	case "get":
		if n.Args[0].Name == "super" {
			c.named("unsupported", "Destructuring into super.x is not supported.")
			return
		}
		c.gen(n.Args[0])
		c.gen(n.Args[1])
		c.emit("rotate")
		c.emit("set")
		c.emit("drop")
	case "load":
		c.named(kind, n.Name)
		if kind == "store" {
			c.emit("drop")
		}
	case "array":
		c.arrayPattern(n, kind)
	case "object":
		c.emit("destructure")
		for i := 0; i < len(n.Args); i++ {
			target := n.Args[i]
			if target != nil && target.Op == "hole" {
				continue
			}
			c.emit("dup")
			if n.Op == "object" {
				if target == nil {
					j := c.emit("objectRest")
					for p := 0; p < i; p += 2 {
						c.code[j].params = append(c.code[j].params, n.Args[p].Name)
					}
				} else {
					c.gen(target)
					c.emit("get")
				}
				i++
				target = n.Args[i]
			} else if target.Op == "spread" {
				c.indexed("rest", i)
				target = target.Args[0]
			} else {
				c.constant(num(float64(i)))
				c.emit("get")
			}
			c.bind(target, kind)
		}
		c.emit("drop")
	case "binary":
		if n.Name != "=" {
			panic("invalid binding pattern")
		}
		c.emit("dup")
		c.emit("literal")
		c.named("binary", "===")
		j := c.emit("false")
		c.emit("drop")
		c.gen(n.Args[1])
		c.patch(j)
		c.bind(n.Args[0], kind)
	default:
		if n.Op == "get" && n.Args[0].Name == "super" {
			c.named("unsupported", "Destructuring into super.x is not supported.")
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
	c.indexed("array", 0)
	for _, arg := range args {
		if arg.Op == "spread" {
			c.emit("literal")
			c.named("load", "__collect")
			c.gen(arg.Args[0])
			c.indexed("call", 1)
			c.emit("extend")
		} else {
			c.gen(arg)
			c.emit("append")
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
	c.emit("literal")
	c.named("load", "__iterator")
	if a[0].Op == "let" || a[0].Op == "const" {
		if target := a[0].Args[0]; target.Op == "load" {
			c.constant(value{K: "tdz"})
			c.named("let", target.Name)
		}
	}
	c.gen(a[1])
	c.constant(boolean(async))
	c.indexed("call", 2)
	c.named("const", "#iter")
	c.emit("literal")
	c.named("let", "#result")
	call := func(name string) {
		c.emit("literal")
		c.named("load", name)
		c.named("load", "#iter")
		c.indexed("call", 1)
		if async {
			c.emit("await")
		}
	}
	h := c.emit("finally")
	c.handlers++
	c.iterate(n.Label, func() {
		if async {
			c.emit("literal")
			c.named("load", "__result")
		}
		call(read)
		if async {
			c.indexed("call", 1)
		}
		c.named("store", "#result")
		c.constant(str("done"))
		c.emit("get")
		c.named("unary", "!")
	}, func() {
		c.named("load", "#iter")
		c.constant(str("active"))
		c.constant(boolean(true))
		c.emit("set")
		c.emit("drop")
		c.enter()
		c.named("load", "#result")
		c.constant(str("value"))
		c.emit("get")
		c.bind(a[0].Args[0], a[0].Op)
		c.code[len(c.code)-1].binding = "iteration"
		c.gen(a[2])
		c.leave()
	}, func() {})
	c.handlers--
	c.emit("normal")
	c.patch(h)
	c.named("load", "#iter")
	c.constant(str("active"))
	c.emit("get")
	skip := c.emit("false")
	catch := c.emit("try")
	call(close)
	c.emit("drop")
	c.emit("endtry")
	end := c.emit("jump")
	c.patch(catch)
	c.emit("closeError")
	c.patch(end)
	c.patch(skip)
	c.emit("complete")
	c.leave()
}
func (c *compiler) hoist(n *syntax.Node) {
	if n == nil || n.Op == "closure" || n.Op == "function" {
		return
	}
	if n.Op == "var" && n.Name != "" {
		c.named("declare", n.Name)
	}
	for _, x := range n.Args {
		c.hoist(x)
	}
}

func (c *compiler) switchStmt(n *syntax.Node) {
	c.gen(n.Args[0])
	c.enter()
	c.named("const", "#switch")
	l := &loop{label: n.Label, depth: c.depth, handlers: c.handlers, parent: c.loop, selection: true}
	c.loop = l
	var labels []int
	def := -1
	for i, cl := range n.Args[1:] {
		for _, fn := range cl.Args[1:] {
			if fn.Op == "function" {
				c.gen(fn.Args[0])
				c.named("fn", fn.Name)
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
		c.named("load", "#switch")
		c.gen(cl.Args[0])
		c.named("binary", "!==")
		labels = append(labels, c.emit("false"))
	}
	fallback := c.emit("jump")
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
	c.named("fn", key)
	c.emit("literal")
	c.named("load", "__iterator")
	c.named("load", key)
	c.constant(boolean(false))
	c.indexed("call", 2)
	c.named("fn", key)
	h := c.emit("finally")
	c.handlers++
	for _, node := range n.Args {
		c.emit("literal")
		c.named("load", "__takeItem")
		c.named("load", key)
		rest := node.Op == "spread"
		c.constant(boolean(rest))
		c.indexed("call", 2)
		if node.Op == "hole" {
			c.emit("drop")
			continue
		}
		if rest {
			node = node.Args[0]
		}
		c.bind(node, kind)
	}
	c.handlers--
	c.emit("normal")
	c.patch(h)
	trap := c.emit("try")
	c.emit("literal")
	c.named("load", "__close")
	c.named("load", key)
	c.indexed("call", 1)
	c.emit("drop")
	c.emit("endtry")
	end := c.emit("jump")
	c.patch(trap)
	c.emit("closeError")
	c.patch(end)
	c.emit("complete")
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
			op := "optional"
			if method {
				op = "optionalMethod"
			}
			exit = append(exit, c.emit(op))
		}
		if link.Op == "get" || link.Op == "optional" {
			c.gen(link.Args[1])
			method = i > 0 && (links[i-1].Op == "call" || links[i-1].Op == "optionalCall")
			if method {
				c.emit("method")
			} else {
				c.emit("get")
			}
		} else {
			if !method {
				c.emit("receiver")
			}
			if c.elements(link.Args[1:]) {
				c.named("spreadCall", "call")
			} else {
				c.indexed("call", len(link.Args)-1)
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
