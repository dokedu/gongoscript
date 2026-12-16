// Package syntax parses the supported JavaScript subset into a syntax tree.
package syntax

import "fmt"

// IncompleteError marks an input that may continue on the next REPL line.
type IncompleteError struct{ error }

type incomplete string

func (p *parser) expected(message string) {
	if p.at("eof") {
		panic(incomplete(message))
	}
	panic(message)
}

type Node struct {
	Grouped    bool
	Start, End int
	Op, Name   string
	Label      string
	Args       []*Node
	Params     []string
}

func tree(op string, args ...*Node) *Node { return &Node{Op: op, Args: args} }
func leaf(op, name string) *Node          { return &Node{Op: op, Name: name} }

type parser struct {
	t        []token
	i, depth int
	sync     bool
}

func Parse(src string) (root *Node, err error) {
	l := lexer{src: src, line: 1, size: len(src)}
	p := parser{}
	defer func() {
		if e := recover(); e != nil {
			line := l.line
			if p.i < len(p.t) {
				line = p.t[p.i].line
			}
			err = fmt.Errorf("line %d: %v", line, e)
			if _, ok := e.(incomplete); ok {
				err = IncompleteError{err}
			}
		}
	}()
	if len(src) > 1<<20 {
		return nil, fmt.Errorf("source exceeds 1 MiB")
	}
	l.scan(0, false)
	l.pos = len(src)
	l.add("eof", "")
	p.t = l.tokens
	return p.list("eof"), nil
}

func (p *parser) cur() token { return p.t[p.i] }
func (p *parser) at(s string) bool {
	t := p.cur()
	return t.kind == s || s != "eof" && t.kind == "id" && t.text == s
}

func (p *parser) eat(s string) bool {
	if !p.at(s) {
		return false
	}
	p.i++
	return true
}

func (p *parser) need(s string) string {
	t := p.cur()
	if !p.eat(s) {
		p.expected(fmt.Sprintf("expected %s, got %q", s, t.text))
	}
	return t.text
}

func (p *parser) nested() func() {
	p.depth++
	if p.depth > 512 {
		panic("nesting limit")
	}
	return func() { p.depth-- }
}

func (p *parser) list(end string) *Node {
	n := tree("list")
	declared := map[string]bool{}
	for !p.eat(end) {
		statement := p.statement()
		if statement.Op == "list" {
			for _, d := range statement.Args {
				if d.Op == "let" || d.Op == "const" {
					if declared[d.Name] {
						panic("duplicate binding " + d.Name)
					}
					declared[d.Name] = true
				}
			}
		}
		n.Args = append(n.Args, statement)
	}
	return n
}

func (p *parser) semi() {
	if !p.eat(";") && !p.at("}") && !p.at("eof") && p.cur().line == p.t[p.i-1].line {
		panic("expected semicolon")
	}
}

func (p *parser) condition() *Node {
	p.need("(")
	n := p.expr(1)
	for p.eat(",") {
		n = tree("sequence", n, p.expr(1))
	}
	p.need(")")
	return n
}
func (p *parser) decl() *Node {
	k := p.cur().text
	p.i++
	n := tree("list")
	for {
		target := p.target()
		d := leaf(k, target.Name)
		if p.eat("=") {
			d.Args = []*Node{p.expr(1)}
			if d.Args[0].Op == "class" && d.Args[0].Name == "" {
				d.Args[0].Name = d.Name
			}
		} else if k == "const" {
			p.expected("const requires initializer")
		}
		if target.Op != "load" {
			d = tree("bind", target, d.Args[0])
			d.Name = k
		}
		n.Args = append(n.Args, d)
		if !p.eat(",") {
			return n
		}
	}
}

func (p *parser) span(n *Node, start int) { n.Start = start; n.End = p.cur().pos }
func (p *parser) statement() *Node {
	start := p.cur().pos
	defer p.nested()()
	switch {
	case p.at("import") && p.t[p.i+1].kind == "id":
		p.i++
		name := p.need("id")
		p.need("from")
		module := p.need("string")
		p.semi()
		d := tree("const", tree("call", leaf("load", "require"), leaf("string", module)))
		d.Name = name
		return d
	case p.eat(";"):
		return tree("list")
	case p.eat("{"):
		return tree("block", p.list("}"))
	case p.eat("if"):
		n := tree("if", p.condition(), p.statement())
		if p.eat("else") {
			n.Args = append(n.Args, p.statement())
		}
		return n
	case p.eat("class"):
		name := p.need("id")
		n := tree("let", p.class(name))
		p.span(n.Args[0], start)
		n.Name = name
		return n
	case p.eat("with"):
		p.condition()
		p.statement()
		return leaf("unsupported", "Syntax 'WithStatement' is not supported.")
	case p.eat("debugger"):
		p.semi()
		return leaf("unsupported", "Syntax 'DebuggerStatement' is not supported.")
	case p.at("using") || p.at("await") && p.t[p.i+1].text == "using":
		p.eat("await")
		p.t[p.i].text = "const"
		n := p.decl()
		p.semi()
		return n
	case p.eat("switch"):
		n := tree("switch", p.condition())
		p.need("{")
		for !p.eat("}") {
			var match *Node
			if p.eat("case") {
				match = p.expr(1)
			} else {
				p.need("default")
			}
			p.need(":")
			cl := tree("case", match)
			for !p.at("case") && !p.at("default") && !p.at("}") {
				cl.Args = append(cl.Args, p.statement())
			}
			n.Args = append(n.Args, cl)
		}
		return n
	case p.eat("do"):
		body := p.statement()
		p.need("while")
		test := p.condition()
		p.eat(";")
		return tree("do", body, test)
	case p.eat("while"):
		return tree("while", p.condition(), p.statement())
	case p.eat("for"):
		return p.iteration()
	case p.at("id") && p.t[p.i+1].kind == ":":
		label := p.need("id")
		p.i++
		n := p.statement()
		n.Label = label
		return n
	case p.at("break") || p.at("continue"):
		op := p.cur().text
		p.i++
		n := tree(op)
		if p.at("id") && p.cur().line == p.t[p.i-1].line {
			n.Label = p.need("id")
		}
		p.semi()
		return n
	case p.eat("try"):
		a := p.statement()
		if p.eat("catch") {
			id := "#error"
			if p.eat("(") {
				id = p.need("id")
				p.need(")")
			}
			a = tree("try", a, p.statement())
			a.Name = id
		} else if !p.at("finally") {
			p.expected("expected catch or finally")
		}
		if p.eat("finally") {
			a = tree("finally", a, p.statement())
		}
		return a
	case p.at("return") || p.at("throw"):
		t := p.cur()
		p.i++
		var x *Node
		if !p.at(";") && !p.at("}") && !p.at("eof") && p.cur().line == t.line {
			x = p.expr(1)
		}
		if x == nil && t.text == "throw" {
			panic("expected thrown value")
		}
		p.semi()
		return tree(t.text, x)
	case p.at("let") || p.at("const") || p.at("var"):
		n := p.decl()
		p.semi()
		return n
	case p.at("function") || p.at("async") && p.t[p.i+1].text == "function":
		async := p.eat("async")
		p.need("function")
		gen := p.eat("*")
		name := p.need("id")
		fn := p.function(async, false)
		p.span(fn, start)
		if gen {
			fn.Name += "generator"
		}
		n := tree("function", fn)
		n.Name = name
		return n
	default:
		x := p.expr(1)
		for p.eat(",") {
			x = tree("sequence", x, p.expr(1))
		}
		p.semi()
		return tree("drop", x)
	}
}

func (p *parser) function(async, arrow bool) *Node {
	old := p.sync
	p.sync = !async
	defer func() { p.sync = old }()
	n := tree("closure")
	var setup []*Node
	if async {
		n.Name = "async"
	}
	if arrow {
		n.Name += "arrow"
	}
	if arrow && p.at("id") {
		n.Params = []string{p.need("id")}
	} else {
		p.need("(")
		for !p.eat(")") {
			rest := p.eat("...")
			target := p.target()
			name := target.Name
			if target.Op != "load" {
				name = fmt.Sprintf("#arg%d", len(n.Params))
			}
			if rest {
				name = "..." + name
			}
			n.Params = append(n.Params, name)
			if p.at("=") || len(setup) > 0 {
				if target.Op == "load" && !rest {
					tmp := fmt.Sprintf("#arg%d", len(n.Params)-1)
					n.Params[len(n.Params)-1] = tmp
					init := tree("parameter", leaf("load", tmp))
					init.Name = name
					if p.eat("=") {
						init.Args = append(init.Args, p.expr(1))
					}
					setup = append(setup, init)
				} else if p.eat("=") {
					check := tree("binary", leaf("load", name), leaf("load", "undefined"))
					check.Name = "==="
					assign := tree("binary", leaf("load", name), p.expr(1))
					assign.Name = "="
					setup = append(setup, tree("if", check, tree("drop", assign)))
				}
			}
			if target.Op != "load" {
				b := tree("bind", target, leaf("load", name))
				b.Name = "let"
				setup = append(setup, b)
			}
			if !p.eat(",") {
				p.need(")")
				break
			}
		}
	}
	if arrow {
		p.need("=>")
	}
	if p.eat("{") {
		n.Args = []*Node{p.list("}")}
	} else if arrow {
		n.Args = []*Node{tree("return", p.expr(1))}
	} else {
		p.expected("expected function body")
	}
	if len(setup) > 0 {
		n.Args = append(n.Args, tree("list", setup...))
	}
	return n
}

func (p *parser) arrow() bool {
	if p.at("id") {
		return p.t[p.i+1].kind == "=>"
	}
	if !p.at("(") {
		return false
	}
	depth := 0
	for i := p.i; i < len(p.t)-1; i++ {
		switch p.t[i].kind {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return p.t[i+1].kind == "=>"
			}
		}
	}
	return false
}

func (p *parser) arguments(end string) []*Node {
	var args []*Node
	for !p.eat(end) {
		if end == "]" && p.eat(",") {
			args = append(args, tree("hole"))
			continue
		}
		args = append(args, p.expr(1))
		if !p.eat(",") {
			p.need(end)
			break
		}
	}
	return args
}

var prec = map[string]int{"=": 1, "??=": 1, "||=": 1, "&&=": 1, "**=": 1, "+=": 1, "-=": 1, "*=": 1, "/=": 1, "%=": 1, "?": 2, "??": 3, "||": 4, "&&": 5, "|": 6, "^": 7, "&": 8, "==": 9, "!=": 9, "===": 9, "!==": 9, "<": 10, ">": 10, "<=": 10, ">=": 10, "instanceof": 10, "in": 10, "<<": 11, ">>": 11, ">>>": 11, "+": 12, "-": 12, "*": 13, "/": 13, "%": 13, "**": 14}

func (p *parser) expr(min int) *Node {
	defer p.nested()()
	var n *Node
	t := p.cur()
	switch {
	case p.eat("interpolation"):
		n = tree("interpolation", p.condition())
	case p.at("async") && (p.t[p.i+1].kind == "id" || p.t[p.i+1].kind == "("):
		p.i++
		if p.eat("function") {
			gen := p.eat("*")
			name := ""
			if p.at("id") {
				name = p.need("id")
			}
			n = p.function(true, false)
			n.Label = name
			if gen {
				n.Name += "generator"
			}
		} else {
			n = p.function(true, true)
		}
	case p.eat("function"):
		gen := p.eat("*")
		name := ""
		if p.at("id") {
			name = p.need("id")
		}
		n = p.function(false, false)
		n.Label = name
		if gen {
			n.Name += "generator"
		}
	case p.arrow():
		n = p.function(false, true)
	case p.at("("):
		n = p.condition()
		n.Grouped = true
	case p.eat("["):
		n = tree("array", p.arguments("]")...)
	case p.eat("{"):
		n = tree("object")
		for !p.eat("}") {
			if p.eat("...") {
				n.Args = append(n.Args, nil, p.expr(1))
			} else {
				methodStart := p.cur().pos
				async := p.at("async") && p.t[p.i+1].kind != ":" && p.t[p.i+1].kind != "(" && p.t[p.i+1].kind != "," && p.t[p.i+1].kind != "}"
				if async {
					p.i++
				}
				gen := p.eat("*")
				accessor := ""
				if (p.at("get") || p.at("set")) && (p.t[p.i+1].kind == "id" || p.t[p.i+1].kind == "[" || p.t[p.i+1].kind == "number" || p.t[p.i+1].kind == "string" || p.t[p.i+1].kind == "bigint") {
					accessor = p.cur().text
					p.i++
				}
				key := p.key()
				v := leaf("load", key.Name)
				if p.eat(":") {
					v = p.expr(1)
				} else if p.eat("=") {
					v = tree("binary", v, p.expr(1))
					v.Name = "="
				} else if p.at("(") {
					v = p.function(async, false)
					p.span(v, methodStart)
					if gen {
						v.Name += "generator"
					}
					if accessor != "" {
						v = tree(accessor+"ter", v)
					}
				}
				n.Args = append(n.Args, key, v)
			}
			if !p.eat(",") {
				p.need("}")
				break
			}
		}
	case p.at("await") && (!p.sync || p.t[p.i+1].kind == "id" && p.t[p.i+1].line == t.line) || p.at("delete") || p.at("~") || p.at("typeof") || p.at("!") || p.at("-") || p.at("+") || p.at("++") || p.at("--") || p.at("void"):
		p.i++
		n = tree("unary", p.expr(15))
		n.Name = t.text
	case p.eat("class"):
		name := ""
		if p.at("id") && !p.at("extends") {
			name = p.need("id")
		}
		n = p.class(name)
	case p.eat("new"):
		if p.eat(".") {
			p.need("target")
			return leaf("unsupported", "new.target is not supported.")
		}
		var ctor *Node
		if p.at("(") {
			ctor = p.condition()
		} else {
			ctor = leaf("load", p.need("id"))
		}
		for p.eat(".") {
			ctor = tree("get", ctor, leaf("string", p.need("id")))
		}
		n = tree("new", ctor)
		if p.eat("(") {
			n.Args = append(n.Args, p.arguments(")")...)
		}
	case p.eat("..."):
		n = tree("spread", p.expr(1))
	case p.eat("yield"):
		delegate := p.eat("*")
		var operand *Node
		if !p.at(";") && !p.at(")") && !p.at("]") && !p.at("}") && !p.at(",") && t.line == p.cur().line {
			operand = p.expr(1)
		}
		n = tree("yield", operand)
		if delegate {
			n.Name = "delegate"
		}
	case p.eat("regexp"):
		n = tree("new", leaf("load", "RegExp"), leaf("string", t.text), leaf("string", p.need("flags")))
	case t.kind == "bigint" || t.kind == "number" || t.kind == "string":
		p.i++
		n = leaf(t.kind, t.text)
	case p.eat("id"):
		n = leaf("load", t.text)
	default:
		p.expected(fmt.Sprintf("unexpected %q", t.text))
	}
	if n.End == 0 {
		p.span(n, t.pos)
	}
	for {
		op := p.cur().kind
		if op == "id" {
			op = p.cur().text
		}
		switch {
		case p.eat("tag"):
			site := tree("template")
			call := tree("call", n, site)
			for {
				raw := leaf("string", p.need("raw"))
				if !p.eat("invalid") {
					raw.Args = []*Node{leaf("string", p.need("cooked"))}
				}
				site.Args = append(site.Args, raw)
				if p.eat("templateEnd") {
					break
				}
				call.Args = append(call.Args, p.condition())
			}
			n = call
		case p.eat("?."):
			if p.eat("(") {
				n = tree("optionalCall", append([]*Node{n}, p.arguments(")")...)...)
			} else if p.eat("[") {
				n = tree("optional", n, p.expr(1))
				p.need("]")
			} else {
				n = tree("optional", n, leaf("string", p.need("id")))
			}
		case p.eat("."):
			n = tree("get", n, leaf("string", p.need("id")))
		case p.eat("["):
			n = tree("get", n, p.expr(1))
			p.need("]")
		case p.eat("("):
			n = tree("call", append([]*Node{n}, p.arguments(")")...)...)
		case (op == "++" || op == "--") && p.cur().line == p.t[p.i-1].line:
			p.i++
			n = tree("post", n)
			n.Name = op
		case prec[op] >= min:
			p.i++
			if op == "?" {
				yes := p.expr(1)
				p.need(":")
				n = tree("cond", n, yes, p.expr(1))
				continue
			}
			next := prec[op] + 1
			if next == 2 || op == "**" {
				next--
			}
			n = tree("binary", n, p.expr(next))
			n.Name = op
		default:
			return n
		}
		p.span(n, t.pos)
	}
}

func IsAssignment(op string) bool { return prec[op] == 1 }
func (p *parser) key() *Node {
	if p.eat("[") {
		k := p.expr(1)
		p.need("]")
		return k
	}
	t := p.cur()
	if t.kind != "id" && t.kind != "bigint" && t.kind != "number" && t.kind != "string" {
		p.expected("expected property")
	}
	p.i++
	return leaf("string", t.text)
}

func (p *parser) target() *Node {
	if p.at("[") || p.at("{") {
		return p.expr(16)
	}
	return leaf("load", p.need("id"))
}

func (p *parser) iteration() *Node {
	async := p.eat("await")
	p.need("(")
	start := p.i
	var init, test, update *Node
	kind := "store"
	if p.at("let") || p.at("const") || p.at("var") {
		kind = p.cur().text
		p.i++
	}
	if p.at("id") || p.at("[") || p.at("{") {
		target := p.target()
		if p.at("of") || p.at("in") {
			op := p.cur().text
			p.i++
			arr := p.expr(1)
			p.need(")")
			if op == "in" {
				arr = tree("call", leaf("load", "__forIn"), arr)
			}
			if async {
				op = "await"
			}
			n := tree("of", tree(kind, target), arr, p.statement())
			n.Name = op
			return n
		}
	}
	p.i = start
	if kind != "store" {
		init = p.decl()
	} else if !p.at(";") {
		init = tree("drop", p.expr(1))
	}
	p.need(";")
	if !p.at(";") {
		test = p.expr(1)
	}
	p.need(";")
	if !p.at(")") {
		update = tree("drop", p.expr(1))
		for p.eat(",") {
			update = tree("list", update, tree("drop", p.expr(1)))
		}
	}
	p.need(")")
	return tree("for", init, test, update, p.statement())
}
