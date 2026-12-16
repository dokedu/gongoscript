package engine

import (
	"math"
	"strconv"
	"strings"
)

// Locale rounding uses the shortest decimal representation as input, rather
// than the exact binary expansion used by toFixed and toPrecision.
func roundDecimal(digits string, keep int) (string, int) {
	if keep < 0 {
		return "0", 0
	}
	if keep >= len(digits) {
		return digits, 0
	}
	if digits[keep] < '5' {
		if keep == 0 {
			return "0", 0
		}
		return digits[:keep], 0
	}
	n := keep
	for n > 0 && digits[n-1] == '9' {
		n--
	}
	if n == 0 {
		return "1", 1
	}
	return digits[:n-1] + string(digits[n-1]+1), 0
}

func (m *machine) numericLocale(v, locale, opts value) string {
	if locale.K == "array" {
		locale = m.Heap[locale.R].arrayValue(0)
	}
	sep, dot := ",", "."
	lang, _, _ := strings.Cut(strings.ToLower(locale.S), "-")
	switch lang {
	case "de", "it", "es", "pt", "nl", "da", "tr":
		sep, dot = ".", ","
	case "fr":
		sep, dot = "\u202f", ","
	case "ru", "pl", "sv", "fi", "cs":
		sep, dot = "\u00a0", ","
	}
	if opts.K == "null" {
		m.fail("TypeError", "Cannot convert null to object")
	}
	option := func(k string) value {
		if opts.K == "" {
			return value{}
		}
		return m.get(opts, k)
	}
	digitOption := func(k string, lo, hi, def int) int {
		a := option(k)
		if a.K == "" {
			return def
		}
		n := m.numericFloat(a)
		if math.IsNaN(n) || n < float64(lo) || n > float64(hi) {
			m.fail("RangeError", k+" value is out of range.")
		}
		return int(n)
	}
	minInt := digitOption("minimumIntegerDigits", 1, 21, 1)
	minFrac := digitOption("minimumFractionDigits", 0, 100, 0)
	maxFrac := digitOption("maximumFractionDigits", minFrac, 100, max(minFrac, 3))
	minSig := digitOption("minimumSignificantDigits", 1, 21, 0)
	maxSig := digitOption("maximumSignificantDigits", max(1, minSig), 21, 0)
	grouping := option("useGrouping")
	group := grouping.K == "" || grouping.truth()
	sign := ""
	s := v.S
	if v.K == "number" {
		if math.IsNaN(v.N) {
			return "NaN"
		}
		if math.Signbit(v.N) {
			sign = "-"
		}
		if math.IsInf(v.N, 0) {
			return sign + "∞"
		}
		s = strconv.FormatFloat(math.Abs(v.N), 'f', -1, 64)
	} else if strings.HasPrefix(s, "-") {
		sign = "-"
		s = s[1:]
	}
	whole, frac, _ := strings.Cut(s, ".")
	digits := strings.TrimLeft(whole+frac, "0")
	pos := len(digits) - len(frac)
	if digits == "" {
		digits = "0"
		pos = 1
	}
	keep := pos + maxFrac
	if minSig != 0 || maxSig != 0 {
		keep = maxSig
		if keep == 0 {
			keep = 21
		}
	}
	digits, carry := roundDecimal(digits, keep)
	pos += carry
	if digits == "0" {
		pos = 1
	}
	if minSig != 0 || maxSig != 0 {
		minFrac = max(0, minSig-pos)
	}
	whole, frac, _ = strings.Cut(decimalPoint(digits, pos), ".")
	frac = strings.TrimRight(frac, "0")
	frac += strings.Repeat("0", max(0, minFrac-len(frac)))
	if len(whole) < minInt {
		whole = strings.Repeat("0", minInt-len(whole)) + whole
	}
	var out strings.Builder
	out.WriteString(sign)
	for i := range whole {
		if group && i > 0 && (len(whole)-i)%3 == 0 {
			out.WriteString(sep)
		}
		out.WriteByte(whole[i])
	}
	if frac != "" {
		out.WriteString(dot)
		out.WriteString(frac)
	}
	m.charge(out.Len())
	return out.String()
}
