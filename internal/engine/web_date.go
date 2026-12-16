package engine

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (m *machine) webDateNumber(v value) (float64, bool) {
	if m.webClass(v) == "Date" && m.Heap[v.R].Web != nil {
		return m.Heap[v.R].Web.Time, true
	}
	return 0, false
}

func webDateMethod(k string) bool {
	if webIn(k, "toString toISOString toUTCString toGMTString toLocaleString toDateString toTimeString toLocaleDateString toLocaleTimeString toJSON valueOf getTime setTime getTimezoneOffset getDay getUTCDay") {
		return true
	}
	if strings.HasPrefix(k, "get") || strings.HasPrefix(k, "set") {
		return webIn(strings.TrimPrefix(k[3:], "UTC"), "FullYear Month Date Hours Minutes Seconds Milliseconds")
	}
	return false
}
func webClip(n float64) float64 {
	if math.Abs(n) > 8.64e15 {
		return math.NaN()
	}
	return math.Trunc(n) + 0
}
func webDateParts(t time.Time) []int {
	return []int{t.Year(), int(t.Month()) - 1, t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond() / 1e6}
}
func (m *machine) webTime(parts []int, start int, args []value, ctor bool) float64 {
	if len(args) == 0 {
		return math.NaN()
	}
	for i, v := range args {
		if i+start >= len(parts) {
			break
		}
		n := m.webNumeric(v)
		if math.IsNaN(n) || math.Abs(n) > 1e16 {
			return math.NaN()
		}
		parts[i+start] = int(n)
	}
	if ctor && parts[0] >= 0 && parts[0] < 100 {
		parts[0] += 1900
	}
	// Normalize smaller fields before time.Date so large millisecond values
	// cannot overflow the platform's int nanoseconds.
	for i := 6; i >= 3; i-- {
		scale := []int{24, 60, 60, 1000}[i-3]
		parts[i-1] += parts[i] / scale
		parts[i] %= scale
	}
	parts[0] += parts[1] / 12
	parts[1] %= 12
	if math.Abs(float64(parts[0])) > 1e6 || math.Abs(float64(parts[2])) > 1e9 {
		return math.NaN()
	}
	t := time.Date(parts[0], time.Month(parts[1]+1), parts[2], parts[3], parts[4], parts[5], parts[6]*1e6, time.UTC)
	return webClip(float64(t.UnixMilli()))
}

var webISO = regexp.MustCompile(`^([+-]\d{6}|\d{4})(?:-(\d{1,2})(?:-(\d{1,2}))?)?(?:[Tt ](\d\d):(\d\d)(?::(\d\d)(?:\.(\d+))?)?)?([Zz]|[+-]\d\d:?\d\d)?$`)
var webTZ = regexp.MustCompile(`(?i)\s+(?:GMT|UTC)?([+-]\d{4}|GMT|UTC|[ECMP][SD]T)$`)

func webParseDate(s string) float64 {
	s = strings.TrimSpace(s)
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	if a := webISO.FindStringSubmatch(s); a != nil {
		year, month, day := atoi(a[1]), atoi(a[2]), atoi(a[3])
		if a[2] == "" {
			month = 1
		}
		if a[3] == "" {
			day = 1
		}
		h, mi, sec, ms := atoi(a[4]), atoi(a[5]), atoi(a[6]), atoi((a[7] + "000")[:3])
		if month < 1 || month > 12 || day < 1 || day > 31 || h > 24 || mi > 59 || sec > 59 || h == 24 && (mi+sec+ms != 0) || a[1] == "-000000" {
			return math.NaN()
		}
		if z := strings.ReplaceAll(a[8], ":", ""); len(z) == 5 {
			zh, zm := atoi(z[1:3]), atoi(z[3:])
			if zh > 23 || zm > 59 {
				return math.NaN()
			}
			off := zh*60 + zm
			if z[0] == '-' {
				off = -off
			}
			mi -= off
		}
		return webClip(float64(time.Date(year, time.Month(month), day, h, mi, sec, ms*1e6, time.UTC).UnixMilli()))
	}
	s, _, _ = strings.Cut(s, " (")
	offset := 0
	if a := webTZ.FindStringSubmatch(s); a != nil {
		s = strings.TrimSuffix(s, a[0])
		z := strings.ToUpper(a[1])
		if z[0] == '+' || z[0] == '-' {
			offset = atoi(z[1:3])*60 + atoi(z[3:])
			if z[0] == '-' {
				offset = -offset
			}
		} else {
			offset = 60 * map[string]int{"PST": -8, "PDT": -7, "MST": -7, "MDT": -6, "CST": -6, "CDT": -5, "EST": -5, "EDT": -4}[z]
		}
	}
	if n := atoi(s); n > 0 && n <= 12 {
		return float64(time.Date(2001, time.Month(n), 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	}
	for _, layout := range []string{"Mon, 2 Jan 2006 15:04:05", "Mon Jan 2 2006 15:04:05", "Monday, January 2, 2006 15:04:05", "Jan 2, 2006", "January 2, 2006", "2 January 2006 15:04", "January 2, 2006 15:04:05", "Jan 2, 2006 15:04:05", "2006/1/2", "1/2/2006", "1/2/2006 3:04 PM", "Jan 2006", "January 2006", "January 2", "Jan 2"} {
		if t, e := time.Parse(layout, s); e == nil {
			if t.Year() == 0 {
				t = t.AddDate(2001, 0, 0)
			}
			return float64(t.UnixMilli() - int64(offset)*60000)
		}
	}
	return math.NaN()
}

func (m *machine) webMakeDate(args []value, construct bool) value {
	now := float64(time.Now().UnixMilli())
	if !construct {
		return str(webDateFormat(now, "toString"))
	}
	v := m.webNew("Date")
	n := now
	if len(args) == 1 {
		a := args[0]
		if a.K == "object" && m.webClass(a) != "Date" {
			a = m.numericPrimitive(a)
		}
		if x, ok := m.webDateNumber(a); ok {
			n = x
		} else if a.K == "string" || a.K == "array" {
			n = webParseDate(m.stringify(a))
		} else {
			n = m.webNumeric(a)
		}
	} else if len(args) > 1 {
		n = m.webTime([]int{0, 0, 1, 0, 0, 0, 0}, 0, args, true)
	}
	m.Heap[v.R].Web.Time = webClip(n)
	return v
}
func webDateFormat(n float64, k string) string {
	if math.IsNaN(n) {
		return "Invalid Date"
	}
	t := time.UnixMilli(int64(n)).UTC()
	y := t.Year()
	year := fmt.Sprintf("%04d", y)
	if y < 0 {
		year = fmt.Sprintf("-%04d", -y)
	}
	localYear := y
	if y <= 0 {
		localYear = 1 - y
	}
	d := fmt.Sprintf("%d/%d/%d", t.Month(), t.Day(), localYear)
	tm := t.Format("3:04:05 PM")
	switch k {
	case "toDateString":
		return t.Format("Mon Jan 02 ") + year
	case "toTimeString":
		return t.Format("15:04:05 GMT+0000 (Coordinated Universal Time)")
	case "toUTCString", "toGMTString":
		return t.Format("Mon, 02 Jan ") + year + t.Format(" 15:04:05 GMT")
	case "toLocaleString":
		return d + ", " + tm
	case "toLocaleDateString":
		return d
	case "toLocaleTimeString":
		return tm
	}
	if y < 0 || y > 9999 {
		year = fmt.Sprintf("%+07d", y)
	}
	return year + t.Format("-01-02T15:04:05.000Z")
}

var webDateFields = map[string]int{"FullYear": 0, "Month": 1, "Date": 2, "Hours": 3, "Minutes": 4, "Seconds": 5, "Milliseconds": 6}

func (m *machine) webDateSet(d value, n float64, field string, args []value) value {
	// Capture the original timestamp before invoking user conversion hooks.
	// Conversion must still run left-to-right for invalid dates.
	limit := 1
	start := webDateFields[field]
	if field == "FullYear" || field == "Month" {
		limit = 3 - start
	} else if start >= 3 {
		limit = 7 - start
	}
	a := make([]value, min(len(args), limit))
	for i := range a {
		a[i] = num(m.numericFloat(args[i]))
	}
	if field == "Time" {
		n = webClip(arg(a, 0).number())
	} else {
		if field == "FullYear" && math.IsNaN(n) {
			n = 0
		}
		if !math.IsNaN(n) {
			n = m.webTime(webDateParts(time.UnixMilli(int64(n)).UTC()), start, a, false)
		}
	}
	m.Heap[d.R].Web.Time = n
	return num(n)
}
func (m *machine) webDate(k string, self value, args []value) value {
	switch k {
	case "now":
		return num(float64(time.Now().UnixMilli()))
	case "UTC":
		return num(m.webTime([]int{0, 0, 1, 0, 0, 0, 0}, 0, args, true))
	case "parse":
		return num(webParseDate(m.stringify(arg(args, 0))))
	}
	n, ok := m.webDateNumber(self)
	if !ok {
		m.webReceiver("Date", k, self)
	}
	if strings.HasPrefix(k, "set") {
		return m.webDateSet(self, n, strings.TrimPrefix(k[3:], "UTC"), args)
	}
	if strings.HasPrefix(k, "toLocale") && (arg(args, 0).K == "null" || arg(args, 1).K == "null") {
		m.fail("TypeError", "Cannot convert undefined or null to object.")
	}
	if k == "valueOf" || k == "getTime" {
		return num(n)
	}
	if strings.HasPrefix(k, "get") {
		if math.IsNaN(n) {
			return num(n)
		}
		t := time.UnixMilli(int64(n)).UTC()
		field := strings.TrimPrefix(k[3:], "UTC")
		if field == "TimezoneOffset" {
			return num(0)
		}
		if field == "Day" {
			return num(float64(t.Weekday()))
		}
		return num(float64(webDateParts(t)[webDateFields[field]]))
	}
	if math.IsNaN(n) {
		if k == "toISOString" {
			m.fail("RangeError", "Invalid time value.")
		}
		if k == "toJSON" {
			return value{K: "null"}
		}
	}
	return str(webDateFormat(n, k))
}
