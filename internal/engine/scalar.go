package engine

import (
	"context"
	"math"
	"slices"
	"strings"
)

// Scalar kernels are closed arithmetic arrow functions. There is no general
// property lookup, coercion or host access here. Only calls through the
// function's own immutable binding can recur.
type scalarKernel struct {
	ops         []scalarOp
	arity, cost int
}
type scalarOp struct {
	kind    byte
	target  int
	literal float64
}

// A conservative budget lets us abandon speculation before any observable
// effect. If a bound fails, the regular VM determines the exact limit/error.
type scalarBudget struct {
	ctx                        context.Context
	steps, bytes, depth, calls int
}

func compileKernel(code []instruction, start, end int, self string) *scalarKernel {
	fn := &code[start]
	if fn.name != "arrow" || fn.binding != "" || len(fn.params) > 2 || end <= start+4 || end-start > 64 {
		return nil
	}
	for i, s := range fn.params {
		if s == "" || strings.HasPrefix(s, "...") || slices.Contains(fn.params[:i], s) {
			return nil
		}
	}
	// Drop the compiler's implicit undefined return; all paths must
	// terminate in a numeric expression.
	first := start + 2
	last := end - 2
	if code[last-1].op != opReturn {
		return nil
	}
	k := &scalarKernel{arity: len(fn.params), cost: end - start, ops: make([]scalarOp, last-first)}
	// Check stack kinds at both ends of each branch. 'f' is a recursive
	// callee and 'u' the VM's explicit undefined receiver.
	var kinds [16]byte
	type shape struct {
		kinds [16]byte
		n     int
		valid bool
	}
	var join [64]shape
	n := 0
	for pc := first; pc < last; pc++ {
		i := pc - first
		if incoming := join[i]; incoming.valid {
			if n < 0 {
				kinds, n = incoming.kinds, incoming.n
			} else if n != incoming.n || !slices.Equal(kinds[:n], incoming.kinds[:n]) {
				return nil
			}
		}
		if n < 0 {
			return nil
		}
		s := &code[pc]
		op := &k.ops[i]
		switch s.op {
		case opLiteral, opLoad:
			if n == len(kinds) {
				return nil
			}
			kinds[n] = 'n'
			if s.op == opLiteral {
				switch s.literal.K {
				case "number":
					op.kind = 'k'
					op.literal = s.literal.N
				case "":
					op.kind = 'u'
					kinds[n] = 'u'
				default:
					return nil
				}
			} else if arg := slices.Index(fn.params, s.name); arg >= 0 {
				op.kind = 'a' + byte(arg)
			} else if self != "" && s.name == self {
				op.kind = 'f'
				kinds[n] = 'f'
			} else {
				return nil
			}
			n++
		case opBinary:
			if n < 2 || kinds[n-1] != 'n' || kinds[n-2] != 'n' {
				return nil
			}
			n--
			switch s.name {
			case "+", "-", "*", "/", "%":
				op.kind = s.name[0]
			case "<", ">", "<=", ">=":
				if pc+1 >= last || code[pc+1].op != opFalse {
					return nil
				}
				op.kind = s.name[0]
				op.target = len(s.name)
				kinds[n-1] = 'b'
			default:
				return nil
			}
		case opFalse, opJump:
			target := s.arg - len(library) - first
			if target <= i || target >= len(k.ops) {
				return nil
			}
			op.target = target
			if s.op == opFalse {
				// Comparisons and their branch are dispatched together.
				if n == 0 || kinds[n-1] != 'b' || join[i].valid {
					return nil
				}
				n--
				op.kind = '?'
			} else {
				op.kind = 'j'
			}
			if incoming := join[target]; incoming.valid && (n != incoming.n || !slices.Equal(kinds[:n], incoming.kinds[:n])) {
				return nil
			}
			join[target] = shape{kinds, n, true}
			// Unconditional jumps have no fallthrough edge.
			if s.op == opJump {
				n = -1
			}
		case opCall:
			if s.arg != 1 || k.arity != 1 || n < 3 || kinds[n-3] != 'u' || kinds[n-2] != 'f' || kinds[n-1] != 'n' {
				return nil
			}
			n -= 2
			kinds[n-1] = 'n'
			op.kind = 'r'
		case opReturn:
			if n != 1 || kinds[0] != 'n' || pc != last-1 {
				return nil
			}
			op.kind = 't'
		default:
			return nil
		}
	}
	return k
}

func (k *scalarKernel) eval(b *scalarBudget, depth int, a, c float64) (float64, bool) {
	b.steps -= k.cost
	b.bytes -= 192 + 96*k.arity
	b.calls++
	if depth > b.depth || b.steps < 0 || b.bytes < 0 || b.calls%128 == 0 && b.ctx.Err() != nil {
		return 0, false
	}
	var stack [16]float64
	n := 0
	for pc := 0; pc < len(k.ops); pc++ {
		op := &k.ops[pc]
		switch op.kind {
		case 'a':
			stack[n] = a
			n++
		case 'b':
			stack[n] = c
			n++
		case 'k':
			stack[n] = op.literal
			n++
		case 'u', 'f':
			n++
		case '+':
			n--
			stack[n-1] += stack[n]
		case '-':
			n--
			stack[n-1] -= stack[n]
		case '*':
			n--
			stack[n-1] *= stack[n]
		case '/':
			n--
			stack[n-1] /= stack[n]
		case '%':
			n--
			stack[n-1] = math.Mod(stack[n-1], stack[n])
		case '<', '>':
			n -= 2
			x, y := stack[n], stack[n+1]
			if op.kind == '>' {
				x, y = y, x
			}
			if !(x < y || op.target == 2 && x == y) {
				pc = k.ops[pc+1].target - 1
			} else {
				pc++
			}
		case 'j':
			pc = op.target - 1
		case 'r':
			x, ok := k.eval(b, depth+1, stack[n-1], 0)
			if !ok {
				return 0, false
			}
			n -= 2
			stack[n-1] = x
		case 't':
			return stack[0], true
		default:
			return 0, false
		}
	}
	return 0, false
}
