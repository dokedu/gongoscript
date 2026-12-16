package engine

import "math"

// A numeric loop is a straight-line set of arithmetic assignments with one
// exit. Keep the original bytecode for the first iteration, type guard misses,
// and partial iterations at an instruction or scheduler boundary.
type numericLoop struct {
	names        []string
	written      [16]bool
	constants    [32]float64
	ops          []numberOp
	length, test int
}

type numberOp struct {
	op        byte
	dst, a, b uint8
}

func planLoops(code []instruction, base int) {
	for end := range code {
		s := &code[end]
		start := s.arg - base
		if s.op == opJump && start >= 0 && start < end && end-start < 64 {
			s.loop = planLoop(code[start:end], base+end+1)
		}
	}
}

// Registers 0..15 hold bindings, 16..31 literals, and 32..63 temporaries.
func planLoop(body []instruction, exit int) *numericLoop {
	var p numericLoop
	p.length = len(body) + 1
	var stack []uint8
	next, constant := uint8(32), uint8(16)
	for i, s := range body {
		if next >= 64 || constant >= 32 {
			return nil
		}
		switch s.op {
		case opLoad, opStore:
			var id uint8
			for int(id) < len(p.names) && p.names[id] != s.name {
				id++
			}
			if id == 16 {
				return nil
			}
			if int(id) == len(p.names) {
				p.names = append(p.names, s.name)
			}
			if s.op == opLoad {
				stack = append(stack, id)
				continue
			}
			// A store may only finish a statement. No live expression
			// may refer to a register whose value has since changed.
			if p.test == 0 || len(stack) != 1 || i+1 >= len(body) || body[i+1].op != opDrop && body[i+1].op != opRestore {
				return nil
			}
			p.written[id] = true
			p.ops = append(p.ops, numberOp{'=', id, stack[0], 0})
		case opLiteral:
			if s.literal.K != "number" {
				return nil
			}
			p.constants[constant] = s.literal.N
			stack = append(stack, constant)
			constant++
		case opBinary:
			if len(stack) < 2 {
				return nil
			}
			n := len(stack) - 2
			op := s.name
			switch op {
			case "+", "-", "*", "/", "%":
				p.ops = append(p.ops, numberOp{op[0], next, stack[n], stack[n+1]})
				stack = append(stack[:n], next)
				next++
			case "<", ">", "<=", ">=":
				if n != 0 || p.test != 0 || i+1 >= len(body) || body[i+1].op != opFalse {
					return nil
				}
				p.ops = append(p.ops, numberOp{op[0], uint8(len(op)), stack[0], stack[1]})
				stack = stack[:0]
			default:
				return nil
			}
		case opFalse:
			if i == 0 || body[i-1].op != opBinary || len(stack) != 0 || p.test != 0 || s.arg != exit {
				return nil
			}
			p.test = i + 1
		case opInc:
			if len(stack) != 1 {
				return nil
			}
			p.constants[constant] = 1
			p.ops = append(p.ops, numberOp{byte(s.arg), next, stack[0], constant})
			stack[0] = next
			next++
			constant++
		case opSave:
			if len(stack) != 1 || i+4 >= len(body) || body[i+1].op != opInc || body[i+2].op != opStore || body[i+3].op != opRestore || body[i+4].op != opDrop {
				return nil
			}
			p.ops = append(p.ops, numberOp{'s', 0, stack[0], 0})
		case opRestore:
			if i < 3 || body[i-3].op != opSave {
				return nil
			}
		case opDrop:
			if len(stack) != 1 {
				return nil
			}
			stack = stack[:0]
		default:
			return nil
		}
	}
	if len(stack) > 0 || p.test == 0 {
		return nil
	}
	return &p
}

func (p *numericLoop) run(m *machine, t *task, f *frame, budget int) {
	if budget < p.length {
		return
	}
	var regs [64]float64
	copy(regs[16:32], p.constants[16:])
	var owners [16]*object
	var slots [16]int
	for i, name := range p.names {
		o, v, slot := m.resolve(f.Env, name)
		slots[i] = slot
		if v.K != "number" || p.written[i] && (o == m.Heap[1] || o.Const[name]) {
			return
		}
		owners[i] = o
		regs[i] = v.N
	}
	saved := t.Saved
	for budget >= p.length {
		for _, op := range p.ops {
			a, b := regs[op.a], regs[op.b]
			switch op.op {
			case '<', '>':
				if op.op == '>' {
					a, b = b, a
				}
				if !(a < b || op.dst == 2 && a == b) {
					m.Instructions += p.test
					f.PC += p.length
					goto done
				}
			case '=':
				regs[op.dst] = a
			case '+':
				regs[op.dst] = a + b
			case '-':
				regs[op.dst] = a - b
			case '*':
				regs[op.dst] = a * b
			case '/':
				regs[op.dst] = a / b
			case '%':
				regs[op.dst] = math.Mod(a, b)
			case 's':
				saved = num(a)
			}
		}
		m.Instructions += p.length
		budget -= p.length
	}
done:
	t.Saved = saved
	for i, name := range p.names {
		if p.written[i] {
			if slots[i] >= 0 {
				owners[i].Items[slots[i]] = num(regs[i])
			} else {
				owners[i].Props[name] = num(regs[i])
			}
		}
	}
}
