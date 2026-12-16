package syntax

// Class members are lowered to closures and field initializers. Initializers
// execute in declaration order, after super() for derived classes.
func (p *parser) class(name string) *Node {
	defer p.nested()()
	var base, ctor *Node
	if p.eat("extends") {
		base = p.expr(1)
	}
	n := tree("class", base)
	n.Name = name
	var fields []*Node
	p.need("{")
	for !p.eat("}") {
		if p.eat(";") {
			continue
		}
		static := p.at("static") && p.t[p.i+1].kind != "("
		if static {
			p.i++
		}
		if static && p.at("{") {
			p.statement()
			n.Args = append(n.Args, leaf("unsupported", "Class static blocks are not supported. Assign static fields instead."))
			continue
		}
		start := p.cur().pos
		accessor := ""
		if (p.at("get") || p.at("set")) && p.t[p.i+1].kind != "(" {
			accessor = p.cur().text
			p.i++
		}
		async := p.eat("async")
		gen := p.eat("*")
		if p.eat("#") {
			n.Args = append(n.Args, leaf("unsupported", "Private class members (#name) are not supported. Use a regular property instead."))
		}
		key := p.key()
		if p.at("(") {
			fn := p.function(async, false)
			p.span(fn, start)
			if gen {
				fn.Name += "generator"
			}
			if key.Name == "constructor" && !static {
				ctor = fn
				continue
			}
			member := tree("method", key, fn)
			member.Name = accessor
			if static {
				member.Label = "static"
			}
			n.Args = append(n.Args, member)
		} else {
			var v *Node
			if p.eat("=") {
				v = p.expr(1)
			}
			p.eat(";")
			field := tree("field", key, v)
			if static {
				field.Label = "static"
				n.Args = append(n.Args, field)
			} else {
				fields = append(fields, field)
			}
		}
	}
	if ctor == nil {
		body := tree("list")
		if base != nil {
			body.Args = append(body.Args, tree("drop", tree("call", leaf("load", "super"), tree("spread", leaf("load", "arguments")))))
		}
		ctor = tree("closure", body)
		ctor.Name = "implicit"
	}
	ctorBody := ctor.Args[0]
	if base == nil {
		ctorBody.Args = append(fields, ctorBody.Args...)
	} else {
		for i, s := range ctorBody.Args {
			if s.Op == "drop" && s.Args[0].Op == "call" && s.Args[0].Args[0].Name == "super" {
				tail := append([]*Node(nil), ctorBody.Args[i+1:]...)
				ctorBody.Args = append(append(ctorBody.Args[:i+1], fields...), tail...)
				break
			}
		}
	}
	n.Args = append(n.Args, tree("constructor", ctor))
	return n
}
