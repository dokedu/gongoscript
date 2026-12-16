package engine

import (
	"math"
	"math/big"
)

// The integer path rounds after every multiply. In particular it must not
// take a rounded reciprocal for negative exponents.
func (m *machine) power(x, y float64) float64 {
	if y == 0 {
		return 1
	}
	if math.IsNaN(y) || math.Abs(x) == 1 && math.IsInf(y, 0) {
		return math.NaN()
	}
	if y > 0 && y < 1<<31 && math.Trunc(y) == y {
		z := 1.
		for n := int(y); n > 0; n >>= 1 {
			if n&1 != 0 {
				z *= x
			}
			x *= x
		}
		return z
	}
	if x == 0 || math.IsNaN(x) || math.IsInf(x, 0) || math.IsInf(y, 0) || x < 0 && math.Trunc(y) != y || math.Abs(y) < 0x1p-60 || math.Abs(y) >= 0x1p63 {
		return math.Pow(x, y)
	}
	if y == .5 {
		return math.Sqrt(x)
	}
	if y == -1 {
		return 1 / x
	}
	// The remaining path approximates libm pow with guard bits, using
	// successive square roots for the binary digits after the point.
	// Bound the exponent range before evaluating powers with big.Float.
	magnitude := math.Log2(math.Abs(x)) * y
	if magnitude > 1100 || magnitude < -1100 {
		return math.Pow(x, y)
	}
	const precision = 160
	base := new(big.Float).SetPrec(precision).SetFloat64(math.Abs(x))
	acc := new(big.Float).SetPrec(precision).SetInt64(1)
	whole, fraction := math.Modf(math.Abs(y))
	if fraction != 0 {
		root := new(big.Float).Copy(base)
		for fraction != 0 {
			root.Sqrt(root)
			fraction *= 2
			if fraction >= 1 {
				acc.Mul(acc, root)
				fraction--
			}
		}
	}
	for n := uint64(whole); n != 0; n >>= 1 {
		if n&1 != 0 {
			acc.Mul(acc, base)
		}
		base.Mul(base, base)
	}
	if y < 0 {
		acc.Quo(big.NewFloat(1), acc)
	}
	result, _ := acc.Float64()
	if x < 0 && uint64(whole)&1 != 0 {
		return -result
	}
	return result
}

func (m *machine) sum(v value) value {
	if m.Heap[v.R].Class == "Set" {
		v = m.collectionMethod("values", v, nil)
	}
	if v.K != "array" || m.Heap[v.R].Props["Symbol.iterator"].K != "" {
		if v.nullish() || m.get(v, "Symbol.iterator").nullish() {
			m.fail("TypeError", "Math.sumPrecise expects an iterable of numbers.")
		}
		v = m.boundaryCall(m.Heap[1].Props["__numericSumItems"], value{}, v)
	}
	// Cover the complete binary64 exponent range and the carry bits of
	// every possible array length. Only the final conversion rounds.
	acc := new(big.Float).SetPrec(2200)
	tmp := new(big.Float)
	inf := 0
	negZero, nan := true, false
	o := m.Heap[v.R]
	for i := 0; i < o.arrayLen(); i++ {
		x := o.arrayValue(i)
		if x.K != "number" {
			m.fail("TypeError", "Math.sumPrecise expects an iterable of numbers.")
		}
		if math.IsNaN(x.N) {
			nan = true
			continue
		}
		if math.IsInf(x.N, 0) {
			sign := 1
			if x.N < 0 {
				sign = -1
			}
			if inf == -sign {
				nan = true
			}
			inf = sign
			continue
		}
		if x.N != 0 || !math.Signbit(x.N) {
			negZero = false
		}
		acc.Add(acc, tmp.SetFloat64(x.N))
	}
	if nan {
		return num(math.NaN())
	}
	if inf != 0 {
		return num(math.Inf(inf))
	}
	if negZero {
		return num(math.Copysign(0, -1))
	}
	result, accuracy := acc.Float64()
	// Psychoscript's signed accumulator advances an exact negative
	// result by one ulp when normalization discards low bits.
	if accuracy == big.Exact && result <= -0x1p-1021 {
		result = math.Nextafter(result, math.Inf(-1))
	}
	return num(result)
}

func (m *machine) hypot(args []value) float64 {
	xs := make([]float64, len(args))
	largest := 0.
	nan := false
	for i, v := range args {
		x := math.Abs(m.numericFloat(v))
		if math.IsNaN(x) {
			nan = true
		} else if x > largest {
			largest = x
		}
		xs[i] = x
	}
	if math.IsInf(largest, 1) {
		return largest
	}
	if nan {
		return math.NaN()
	}
	if len(xs) < 2 || largest == 0 {
		return largest
	}
	if len(xs) == 2 {
		a, b := big.NewFloat(xs[0]).SetPrec(128), big.NewFloat(xs[1]).SetPrec(128)
		a.Mul(a, a)
		b.Mul(b, b)
		a.Add(a, b)
		n, _ := a.Sqrt(a).Float64()
		return n
	}
	sum := 0.
	for _, x := range xs {
		f := x / largest
		sum = math.FMA(f, f, sum)
	}
	return largest * math.Sqrt(sum)
}

func (m *machine) mathBuiltin(k string, args []value) value {
	switch k {
	case "sumPrecise":
		return m.sum(arg(args, 0))
	case "hypot":
		return num(m.hypot(args))
	case "max", "min":
		x := math.Inf(-1)
		if k == "min" {
			x = -x
		}
		for _, v := range args {
			y := m.numericFloat(v)
			if k == "max" {
				x = max(x, y)
			} else {
				x = min(x, y)
			}
		}
		return num(x)
	}
	x := m.numericFloat(arg(args, 0))
	switch k {
	case "pow":
		x = m.power(x, m.numericFloat(arg(args, 1)))
	case "sign":
		if x != 0 && !math.IsNaN(x) {
			x = math.Copysign(1, x)
		}
	case "abs":
		x = math.Abs(x)
	case "ceil":
		x = math.Ceil(x)
	case "floor":
		x = math.Floor(x)
	case "trunc":
		x = math.Trunc(x)
	case "sqrt":
		x = math.Sqrt(x)
	case "round":
		f := math.Floor(x)
		if x-f >= .5 {
			f++
		}
		x = math.Copysign(f, x)
	case "fround":
		x = float64(float32(x))
	case "f16round":
		if math.Abs(x) >= 65520 {
			return num(math.Copysign(math.Inf(1), x))
		}
		_, e := math.Frexp(x)
		step := math.Ldexp(1, max(-24, e-11))
		x = step * math.RoundToEven(x/step)
	}
	return num(x)
}
