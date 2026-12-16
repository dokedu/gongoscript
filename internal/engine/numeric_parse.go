package engine

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode"
)

func numericTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r) })
}

func numericPrefixLength(s string, base int) int {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if strings.IndexByte(numericDigits[:base], c) < 0 {
			return i
		}
	}
	return len(s)
}

func parseIntegerPrefix(s string, radix float64) float64 {
	s = numericTrim(s)
	neg := strings.HasPrefix(s, "-")
	if neg || strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	base := 0
	if !math.IsNaN(radix) && !math.IsInf(radix, 0) {
		base = int(int32(int64(math.Mod(radix, 1<<32))))
	}
	if (base == 0 || base == 16) && (strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X")) {
		s = s[2:]
		base = 16
	}
	if base == 0 {
		base = 10
	}
	if base < 2 || base > 36 {
		return math.NaN()
	}
	end := numericPrefixLength(s, base)
	if end == 0 {
		return math.NaN()
	}
	n := parseUnsigned(s[:end], base)
	if neg {
		return -n
	}
	return n
}

func parseUnsigned(s string, base int) float64 {
	if s == "" {
		return math.NaN()
	}
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return 0
	}
	if len(s) > 1024 {
		if numericPrefixLength(s, base) != len(s) {
			return math.NaN()
		}
		return math.Inf(1)
	}
	if s[0] == '+' || s[0] == '-' {
		return math.NaN()
	}
	z, ok := new(big.Int).SetString(s, base)
	if !ok {
		return math.NaN()
	}
	n, _ := z.Float64()
	return n
}

// parseFloat consumes a decimal prefix; Number requires the entire string,
// and also accepts unsigned binary, octal and hexadecimal integers.
func parseDecimal(s string, prefix bool) float64 {
	s = numericTrim(s)
	if !prefix {
		if s == "" {
			return 0
		}
		if len(s) >= 2 && s[0] == '0' {
			switch s[1] {
			case 'b', 'B':
				return parseUnsigned(s[2:], 2)
			case 'o', 'O':
				return parseUnsigned(s[2:], 8)
			case 'x', 'X':
				return parseUnsigned(s[2:], 16)
			}
		}
	}
	i := 0
	sign := func() {
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
	}
	digits := func() int {
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return i - start
	}
	sign()
	if strings.HasPrefix(s[i:], "Infinity") && (prefix || len(s) == i+8) {
		if s[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	}
	n := digits()
	if i < len(s) && s[i] == '.' {
		i++
		n += digits()
	}
	if n == 0 {
		return math.NaN()
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		e := i
		i++
		sign()
		if digits() == 0 {
			i = e
		}
	}
	if !prefix && i != len(s) {
		return math.NaN()
	}
	f, _ := strconv.ParseFloat(s[:i], 64)
	return f
}
