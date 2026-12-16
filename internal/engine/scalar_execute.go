package engine

import (
	"context"
	"math"
	"slices"
)

// tryScalar interprets a side-effect-free prefix on a private value stack.
// It can only return a number. Anything needing object identity, a host,
// unusual limits or suspension uses the full VM from the beginning.
func (s *Script) tryScalar(ctx context.Context, limits Limits, image Bootstrap) (Result, bool) {
	if image == nil || len(s.code) > 128 || ctx.Err() != nil {
		return Result{}, false
	}
	boot := image()
	if boot == nil {
		return Result{}, false
	}
	l := limits.defaults()
	b := scalarBudget{ctx: ctx, steps: l.MaxInstructions - boot.instructions - len(s.code), bytes: l.MaxHeapBytes - boot.allocated - 32, depth: min(l.MaxCallDepth, 256)}
	if b.steps < 0 || b.bytes < 0 {
		return Result{}, false
	}
	var stack [16]value
	var arrays [16][]float64
	var rows [16]packedRows
	var fixed [16]bool
	var scopes [16]int
	ns := 0
	var vars [16]value
	var names [16]string
	n, na, nv := 0, 0, 0
	for pc := 0; pc < len(s.code); pc++ {
		if p := s.builders[pc]; p != nil {
			if n != 0 || !p.pack(&b, names[:nv], vars[:nv], fixed[:nv], &arrays, &rows) {
				return Result{}, false
			}
			pc += p.length - 1
			continue
		}
		ins := &s.code[pc]
		if n >= len(stack) || b.bytes < 0 || b.steps < 0 {
			break
		}
		switch ins.op {
		case opScope:
			if ns == len(scopes) {
				return Result{}, false
			}
			scopes[ns] = nv
			ns++
			b.bytes -= 192
		case opLeave:
			if ns == 0 {
				return Result{}, false
			}
			ns--
			nv = scopes[ns]
		case opGet:
			if n < 2 {
				return Result{}, false
			}
			obj, key := stack[n-2], stack[n-1]
			n--
			switch obj.K {
			case "array":
				r := &rows[obj.R]
				if key == str("length") {
					length := len(arrays[obj.R])
					if r.shape != nil {
						length = r.length()
					}
					stack[n-1] = num(float64(length))
				} else if r.shape != nil && key.K == "number" && key.N >= 0 && key.N < float64(r.length()) && math.Trunc(key.N) == key.N {
					stack[n-1] = value{K: "record", R: obj.R, N: key.N}
				} else {
					return Result{}, false
				}
			case "record":
				r := &rows[obj.R]
				j := slices.Index(r.shape.keys, key.S)
				if key.K != "string" || j < 0 {
					return Result{}, false
				}
				stack[n-1] = num(r.data[int(obj.N)*len(r.shape.keys)+j])
			default:
				return Result{}, false
			}
		case opLiteral:
			stack[n] = ins.literal
			n++
		case opLoad:
			i := slices.Index(names[:nv], ins.name)
			if i < 0 {
				return Result{}, false
			}
			stack[n] = vars[i]
			n++
		case opConst, opLet:
			if n < 1 || nv == len(names) || slices.Contains(names[:nv], ins.name) {
				return Result{}, false
			}
			n--
			fixed[nv] = ins.op == opConst
			names[nv] = ins.name
			vars[nv] = stack[n]
			nv++
			b.bytes -= 96
		case opArray:
			if na == len(arrays) || n < ins.arg {
				return Result{}, false
			}
			n -= ins.arg
			a := make([]float64, ins.arg)
			for i := range a {
				if stack[n+i].K != "number" {
					return Result{}, false
				}
				a[i] = stack[n+i].N
			}
			b.bytes -= 192 + 64*len(a)
			arrays[na] = a
			stack[n] = value{K: "array", R: na}
			n++
			na++
		case opMethod:
			if n < 2 || stack[n-2].K != "array" || stack[n-1].K != "string" {
				return Result{}, false
			}
			switch stack[n-1].S {
			case "map", "reduce":
				stack[n-1].K = "method"
			default:
				return Result{}, false
			}
		case opClosure:
			if s.kernels[pc] == nil {
				return Result{}, false
			}

			stack[n] = value{K: "closure", R: pc}
			n++
			b.bytes -= 192
			pc = s.code[pc+1].arg - len(library) - 1
		case opCall:
			base := n - ins.arg - 2
			if base < 0 {
				return Result{}, false
			}
			self, fn := stack[base], stack[base+1]
			args := stack[base+2 : n]
			n = base + 1
			if fn.K == "closure" && self.K == "" {
				k := s.kernels[fn.R]
				if len(args) != k.arity {
					return Result{}, false
				}
				var v [2]float64
				for i, x := range args {
					if x.K != "number" {
						return Result{}, false
					}
					v[i] = x.N
				}
				x, ok := k.eval(&b, 1, v[0], v[1])
				if !ok {
					return Result{}, false
				}
				stack[base] = num(x)
				continue
			}
			if self.K != "array" || fn.K != "method" || len(args) < 1 || args[0].K != "closure" {
				return Result{}, false
			}
			k := s.kernels[args[0].R]
			if rows[self.R].shape != nil {
				return Result{}, false
			}
			a := arrays[self.R]
			// Upper bounds cover setup and each dense iteration of the
			// embedded map/reduce helpers, excluding the callback itself.
			b.bytes -= 4096 + len(a)*1024
			b.steps -= 128 + len(a)*128
			if b.bytes < 0 || b.steps < 0 {
				return Result{}, false
			}
			if fn.S == "map" {
				if len(args) != 1 || na == len(arrays) {
					return Result{}, false
				}
				out := make([]float64, len(a))
				for i, x := range a {
					y, ok := k.eval(&b, 1, x, float64(i))
					if !ok {
						return Result{}, false
					}
					out[i] = y
				}
				arrays[na] = out
				stack[base] = value{K: "array", R: na}
				na++
			} else {
				var acc float64
				if len(args) == 2 && args[1].K == "number" {
					acc = args[1].N
				} else if len(args) == 1 && len(a) > 0 {
					acc = a[0]
					a = a[1:]
				} else {
					return Result{}, false
				}
				for _, x := range a {
					y, ok := k.eval(&b, 1, acc, x)
					if !ok {
						return Result{}, false
					}
					acc = y
				}
				stack[base] = num(acc)
			}
		case opReturn:
			if n != 1 || stack[0].K != "number" || ctx.Err() != nil {
				return Result{}, false
			}
			x := stack[0].N
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return Result{}, true
			}
			return Result{Value: x}, true
		default:
			return Result{}, false
		}
	}
	return Result{}, false
}

func (s *Script) planKernels() {
	if len(s.code) > 128 {
		return
	}
	for pc, ins := range s.code {
		if ins.loop != nil && ins.loop.shape != nil {
			if s.builders == nil {
				s.builders = make(map[int]*numericLoop)
			}
			s.builders[ins.arg-len(library)] = ins.loop
		}
		if ins.op != opClosure {
			continue
		}
		end := s.code[pc+1].arg - len(library)
		self := ""
		if end < len(s.code) && s.code[end].op == opConst {
			self = s.code[end].name
		}
		if k := compileKernel(s.code, pc, end, self); k != nil {
			if s.kernels == nil {
				s.kernels = make(map[int]*scalarKernel)
			}
			s.kernels[pc] = k
		}
	}
}
