package engine

import (
	"cmp"
	"math"
	"math/big"
	"strconv"
	"strings"
)

const maxBits = 1 << 20

func integer(v value) *big.Int {
	n, _ := new(big.Int).SetString(v.S, 10)
	if n == nil {
		return new(big.Int)
	}
	return n
}

func (m *machine) bigValue(z *big.Int) value {
	if z.BitLen() >= maxBits {
		m.fail("RangeError", "Maximum BigInt size exceeded")
	}
	m.charge(16 + z.BitLen()/3)
	return value{K: "bigint", S: z.String()}
}

// For out-of-range strings comparisons only need the sign and the fact
// that the magnitude is larger than every representable BigInt. Avoid
// quadratic decimal conversion on arbitrarily long inputs.
func parseBig(s string) (*big.Int, bool) {
	s = numericTrim(s)
	if s == "" {
		return new(big.Int), true
	}
	neg := s[0] == '-'
	base, limit := 10, int(float64(maxBits)*math.Log10(2))+1
	if neg || s[0] == '+' {
		s = s[1:]
	} else if len(s) >= 2 && s[0] == '0' {
		switch s[1] {
		case 'x', 'X':
			base, limit, s = 16, maxBits/4, s[2:]
		case 'o', 'O':
			base, limit, s = 8, (maxBits+2)/3, s[2:]
		case 'b', 'B':
			base, limit, s = 2, maxBits, s[2:]
		}
	}
	if s == "" {
		return nil, false
	}
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return new(big.Int), true
	}
	var z *big.Int
	if len(s) > limit {
		if numericPrefixLength(s, base) != len(s) {
			return nil, false
		}
		z = new(big.Int).Lsh(big.NewInt(1), maxBits)
	} else {
		if s[0] == '+' || s[0] == '-' {
			return nil, false
		}
		var ok bool
		z, ok = new(big.Int).SetString(s, base)
		if !ok {
			return nil, false
		}
	}
	if neg {
		z.Neg(z)
	}
	return z, true
}

func (m *machine) toBig(v value, allowNumber bool) *big.Int {
	v = m.numericPrimitive(v)
	switch v.K {
	case "bigint":
		return integer(v)
	case "boolean":
		return big.NewInt(int64(v.N))
	case "number":
		if allowNumber {
			if math.IsInf(v.N, 0) || math.IsNaN(v.N) || math.Trunc(v.N) != v.N {
				m.fail("RangeError", "The number "+v.text()+" cannot be converted to a BigInt because it is not an integer.")
			}
			z, _ := new(big.Float).SetFloat64(v.N).Int(nil)
			return z
		}
	case "string":
		z, ok := parseBig(v.S)
		if ok {
			if z.BitLen() >= maxBits {
				m.fail("RangeError", "Maximum BigInt size exceeded")
			}
			return z
		}
		m.fail("SyntaxError", "Cannot convert "+strconv.Quote(v.S[:min(64, len(v.S))])+" to a BigInt.")
	}
	desc := v.text()
	if !v.nullish() {
		desc = "a " + v.K
	}
	m.fail("TypeError", "Cannot convert "+desc+" to a BigInt.")
	return nil
}

func (m *machine) bigBinary(op string, a, b value) value {
	if op == "===" || op == "!==" {
		return boolean((a == b) == (op == "==="))
	}
	if op == "==" || op == "!=" || op == "<" || op == ">" || op == "<=" || op == ">=" {
		reverse := a.K != "bigint"
		if reverse {
			a, b = b, a
		}
		b = m.numericPrimitive(b)
		var cmp int
		switch b.K {
		case "bigint":
			cmp = compareBigText(a.S, b.S)
		case "string":
			y, ok := parseBig(b.S)
			if !ok {
				return boolean(op == "!=")
			}
			cmp = integer(a).Cmp(y)
		case "number", "boolean", "null":
			if math.IsNaN(b.N) || b.K == "null" && (op == "==" || op == "!=") {
				return boolean(op == "!=")
			}
			cmp = new(big.Float).SetInt(integer(a)).Cmp(new(big.Float).SetFloat64(b.N))
		default:
			return boolean(op == "!=")
		}
		if reverse {
			cmp = -cmp
		}
		switch op {
		case "==":
			return boolean(cmp == 0)
		case "!=":
			return boolean(cmp != 0)
		case "<":
			return boolean(cmp < 0)
		case ">":
			return boolean(cmp > 0)
		case "<=":
			return boolean(cmp <= 0)
		default:
			return boolean(cmp >= 0)
		}
	}
	if a.K != "bigint" || b.K != "bigint" {
		m.fail("TypeError", "Cannot mix BigInt and other types, use explicit conversions")
	}
	x, y := integer(a), integer(b)
	switch op {
	case "+":
		x.Add(x, y)
	case "-":
		x.Sub(x, y)
	case "*":
		x.Mul(x, y)
	case "/", "%":
		if y.Sign() == 0 {
			m.fail("RangeError", "Division by zero")
		}
		if op == "/" {
			x.Quo(x, y)
		} else {
			x.Rem(x, y)
		}
	case "&":
		x.And(x, y)
	case "|":
		x.Or(x, y)
	case "^":
		x.Xor(x, y)
	case ">>>":
		m.fail("TypeError", "BigInts have no unsigned right shift, use >> instead")
	case "<<", ">>":
		if op == ">>" {
			y.Neg(y)
		}
		if y.Sign() < 0 {
			y.Neg(y)
			if y.BitLen() > 20 {
				x.Rsh(x, maxBits)
			} else {
				x.Rsh(x, uint(y.Uint64()))
			}
		} else if x.Sign() != 0 {
			if y.BitLen() > 20 {
				m.fail("RangeError", "Maximum BigInt size exceeded")
			}
			x.Lsh(x, uint(y.Uint64()))
		}
	case "**":
		if y.Sign() < 0 {
			m.fail("RangeError", "Exponent must be positive")
		}
		if x.BitLen() > 1 && (y.BitLen() > 20 || y.Int64()*int64(x.BitLen()-1) > maxBits) {
			m.fail("RangeError", "Maximum BigInt size exceeded")
		}
		if x.BitLen() <= 1 && y.Sign() > 0 {
			if x.Sign() < 0 && y.Bit(0) == 0 {
				x.Neg(x)
			}
		} else {
			x.Exp(x, y, nil)
		}
	}
	return m.bigValue(x)
}

func (m *machine) bigUnary(op string, x value) value {
	switch op {
	case "+":
		m.fail("TypeError", "Cannot convert a BigInt value to a number.")
	case "-":
		z := integer(x)
		return m.bigValue(z.Neg(z))
	case "~":
		z := integer(x)
		return m.bigValue(z.Not(z))
	}
	return unary(op, x)
}

func (m *machine) bigWidth(signed bool, width, v value) value {
	n := m.numericIndex(width)
	if n < 0 || n >= 1<<53 {
		m.fail("RangeError", "Invalid value: not (convertible to) a safe integer.")
	}
	x := m.toBig(v, false)
	if n == 0 {
		return m.bigValue(new(big.Int))
	}
	if n > maxBits {
		if !signed && x.Sign() < 0 {
			m.fail("RangeError", "Maximum BigInt size exceeded")
		}
		return m.bigValue(x)
	}
	bits := uint(n)
	if x.BitLen() < int(bits) && (signed || x.Sign() >= 0) {
		return m.bigValue(x)
	}
	modulus := new(big.Int).Lsh(big.NewInt(1), bits)
	x.Mod(x, modulus)
	if signed && x.Bit(int(bits-1)) != 0 {
		x.Sub(x, modulus)
	}
	return m.bigValue(x)
}

// BigInts are stored as canonical signed decimals. Comparing their lengths
// before lexicographic order avoids parsing every element on every comparison.
func compareBigText(x, y string) int {
	a, b := x[0] == '-', y[0] == '-'
	if a != b {
		if a {
			return -1
		}
		return 1
	}
	if a {
		x, y = y, x
	}
	if len(x) != len(y) {
		return cmp.Compare(len(x), len(y))
	}
	return strings.Compare(x, y)
}
