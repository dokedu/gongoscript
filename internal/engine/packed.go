package engine

import "slices"

// Homogeneous records in a local array share one set of keys. Each row is
// stored in field order without allocating a map or a heap object. Operations
// that could observe identity or change the shape require the ordinary VM.
type recordShape struct {
	array        string
	keys         []string
	width, bytes int
}

type packedRows struct {
	shape *recordShape
	data  []float64
}

func (r *packedRows) length() int { return len(r.data) / len(r.shape.keys) }

// The caller has consumed a push method lookup and the start of an object
// literal. Accept only constant keys and numeric constants or lexical loads.
func (p *numericLoop) planRecord(code []instruction, constant *uint8) *recordShape {
	shape := &recordShape{array: code[0].name, bytes: 192 + 64}
	i := 4
	for range code[3].arg {
		if i+6 > len(code) {
			return nil
		}
		field := code[i : i+6]
		if field[0].op != opDup || field[1].op != opLiteral || field[1].literal.K != "string" || field[2].op != opKey || field[4].op != opDefine || field[5].op != opDrop {
			return nil
		}
		key := field[1].literal.S
		if slices.Contains(shape.keys, key) {
			return nil
		}
		shape.keys = append(shape.keys, key)
		shape.bytes += 128 + len(key)
		var src uint8
		switch x := field[3]; x.op {
		case opLoad:
			src = p.binding(x.name)
			if src == 16 {
				return nil
			}
		case opLiteral:
			if x.literal.K != "number" || *constant >= 32 {
				return nil
			}
			src = *constant
			p.constants[src] = x.literal.N
			(*constant)++
		default:
			return nil
		}
		p.ops = append(p.ops, numberOp{op: 'p', a: src})
		i += 6
	}
	if len(shape.keys) == 0 || i+2 > len(code) || code[i].op != opCall || code[i].arg != 1 || code[i+1].op != opDrop {
		return nil
	}
	shape.width = i + 2
	return shape
}

func (p *numericLoop) pack(b *scalarBudget, names []string, vars []value, fixed []bool, arrays *[16][]float64, rows *[16]packedRows) bool {
	dest := slices.Index(names, p.shape.array)
	if dest < 0 || vars[dest].K != "array" {
		return false
	}
	id := vars[dest].R
	if len(arrays[id]) != 0 || rows[id].shape != nil {
		return false
	}
	var slots [16]int
	var regs [64]float64
	copy(regs[16:32], p.constants[16:])
	for i, name := range p.names {
		j := slices.Index(names, name)
		if j < 0 || vars[j].K != "number" || fixed[j] && p.written[i] {
			return false
		}
		slots[i] = j
		regs[i] = vars[j].N
	}
	r := &rows[id]
	r.shape = p.shape
	for {
		count := min(256, b.steps/p.length, b.bytes/p.shape.bytes)
		if count <= 0 || b.ctx.Err() != nil {
			return false
		}
		used, exit, _, _ := p.evaluate(&regs, count*p.length, r)
		b.steps -= used
		b.bytes -= used / p.length * p.shape.bytes
		if r.length() > maxMaterializedArray {
			return false
		}
		if exit {
			break
		}
	}
	for i := range p.names {
		if p.written[i] {
			vars[slots[i]] = num(regs[i])
		}
	}
	return true
}
