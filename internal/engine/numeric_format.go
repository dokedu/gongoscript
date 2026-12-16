package engine

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

const numericDigits = "0123456789abcdefghijklmnopqrstuvwxyz"

// Scale the exact binary value, rounding halfway cases away from zero (unlike
// strconv's nearest-even rounding). The decimal exponent can change on carry.
func significant(x float64, digits int) (string, int) {
	if x == 0 {
		return strings.Repeat("0", digits), 0
	}
	// A shortest representation can cross a decade boundary (e.g. 1e-7).
	s := strconv.FormatFloat(x, 'e', 100, 64)
	_, ex, _ := strings.Cut(s, "e")
	exp, _ := strconv.Atoi(ex)
	r := new(big.Rat).SetFloat64(x)
	places := digits - 1 - exp
	if places < 0 {
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-places)), nil)
		r.Quo(r, new(big.Rat).SetInt(scale))
		places = 0
	}
	text := strings.Replace(r.FloatString(places), ".", "", 1)
	text = strings.TrimLeft(text, "0")
	if len(text) > digits {
		exp++
		text = text[:digits]
	}
	return text, exp
}

func decimalPoint(digits string, pos int) string {
	switch {
	case pos <= 0:
		return "0." + strings.Repeat("0", -pos) + digits
	case pos >= len(digits):
		return digits + strings.Repeat("0", pos-len(digits))
	default:
		return digits[:pos] + "." + digits[pos:]
	}
}

func (m *machine) numberMethod(k string, v value, args []value) value {
	a, b := arg(args, 0), arg(args, 1)
	switch k {
	case "isNaN":
		return boolean(a.K == "number" && math.IsNaN(a.N))
	case "isFinite":
		return boolean(a.K == "number" && !math.IsNaN(a.N) && !math.IsInf(a.N, 0))
	case "isInteger", "isSafeInteger":
		return boolean(a.K == "number" && math.Trunc(a.N) == a.N && !math.IsInf(a.N, 0) && (k == "isInteger" || math.Abs(a.N) < 1<<53))
	case "parseInt":
		return num(parseIntegerPrefix(m.stringify(m.numericCoerce(a, "string")), m.numericFloat(b)))
	case "parseFloat":
		return num(parseDecimal(m.stringify(m.numericCoerce(a, "string")), true))
	case "valueOf":
		return v
	case "toLocaleString":
		return str(m.numericLocale(v, a, b))
	case "toString":
		radix := 10
		if a.K != "" {
			radix = int(m.numericFloat(a))
		}
		if radix < 2 || radix > 36 {
			if v.K == "bigint" {
				m.fail("RangeError", "toString() radix must be between 2 and 36.")
			}
			m.fail("RangeError", "toString() radix argument must be between 2 and 36")
		}
		if radix == 10 {
			return str(v.text())
		}
		if v.K == "bigint" {
			m.charge(len(v.S) * 4)
			return str(integer(v).Text(radix))
		}
		return str(radixString(v.N, radix))
	}
	x := v.N
	if k == "toPrecision" && a.K == "" {
		return str(v.text())
	}
	n := m.numericIndex(a)
	finite := !math.IsNaN(x) && !math.IsInf(x, 0)
	if !finite && k != "toFixed" {
		return str(v.text())
	}
	lo := 0
	if k == "toPrecision" {
		lo = 1
	}
	if n < float64(lo) || n > 100 {
		m.fail("RangeError", k+"() argument must be between "+strconv.Itoa(lo)+" and 100")
	}
	if !finite || k == "toFixed" && math.Abs(x) >= 1e21 {
		return str(v.text())
	}
	if x == 0 {
		x = 0
	}
	if k == "toFixed" {
		return str(new(big.Rat).SetFloat64(x).FloatString(int(n)))
	}
	sign := ""
	if x < 0 {
		sign = "-"
		x = -x
	}
	if k == "toExponential" && a.K == "" {
		s := strconv.FormatFloat(x, 'e', -1, 64)
		return str(sign + strings.Replace(strings.Replace(s, "e-0", "e-", 1), "e+0", "e+", 1))
	}
	if k == "toExponential" {
		n++
	}
	digits, exp := significant(x, int(n))
	if k == "toPrecision" && exp >= -6 && exp < len(digits) {
		return str(sign + decimalPoint(digits, exp+1))
	}
	e := strconv.Itoa(exp)
	if exp >= 0 {
		e = "+" + e
	}
	return str(sign + decimalPoint(digits, 1) + "e" + e)
}

// Generate fractional digits until the nearer grid point lies within half
// an ulp. Keep the error bound integral even at the subnormal boundary.
func radixString(x float64, base int) string {
	if x == 0 || math.IsInf(x, 0) || math.IsNaN(x) {
		return num(x).text()
	}
	sign := ""
	if x < 0 {
		x = -x
		sign = "-"
	}
	whole, frac := math.Modf(x)
	z, _ := new(big.Float).SetFloat64(whole).Int(nil)
	if frac == 0 {
		return sign + z.Text(base)
	}
	mantissa, exp := math.Frexp(x)
	asymmetric := mantissa == .5 && exp > -1021
	inclusive := math.Float64bits(x)&1 == 0
	odd := z.Bit(0) == 1
	shift := uint(54 - max(-1021, exp))
	den := new(big.Int).Lsh(big.NewInt(1), shift)
	rem, _ := new(big.Float).SetMantExp(new(big.Float).SetFloat64(frac), int(shift)).Int(nil)
	scale := big.NewInt(1)
	b := big.NewInt(int64(base))
	var dist, digit big.Int
	var buf []byte
	for {
		scale.Mul(scale, b)
		rem.Mul(rem, b)
		digit.QuoRem(rem, den, rem)
		buf = append(buf, byte(digit.Uint64()))
		odd = (odd && base%2 != 0) != (digit.Bit(0) != 0)
		dist.Sub(den, rem)
		cmp := rem.Cmp(&dist)
		if cmp < 0 || cmp == 0 && !odd {
			// Powers of two have a smaller spacing below than above.
			if asymmetric {
				dist.Lsh(rem, 1)
			} else {
				dist.Set(rem)
			}
			if c := dist.Cmp(scale); c < 0 || c == 0 && inclusive {
				break
			}
			continue
		}
		if c := dist.Cmp(scale); c < 0 || c == 0 && inclusive {
			for len(buf) > 0 && buf[len(buf)-1] == byte(base-1) {
				buf = buf[:len(buf)-1]
			}
			if len(buf) == 0 {
				return sign + z.Add(z, big.NewInt(1)).Text(base)
			}
			buf[len(buf)-1]++
			break
		}
	}
	for i, d := range buf {
		buf[i] = numericDigits[d]
	}
	return sign + z.Text(base) + "." + string(buf)
}
