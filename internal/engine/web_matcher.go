package engine

import (
	"slices"
	"strconv"
	"strings"
)

type webSpan struct{ start, end int }
type webNext func(int, []webSpan) bool
type webMatcher struct {
	m       *machine
	re      *webRE
	text    []rune
	offsets []int
	input   string
	depth   int
}

func (m *machine) webMatcher(w *webData, s string) *webMatcher {
	m.charge(20*len(s) + 128*len(w.Pattern))
	re, msg := webCompile(w.Pattern, w.Flags)
	if msg != "" {
		m.fail("SyntaxError", msg)
	}
	x := &webMatcher{m: m, re: re, text: webRunes(s, re.unicode), input: s}
	x.offsets = make([]int, len(x.text)+1)
	for i, c := range x.text {
		x.offsets[i+1] = x.offsets[i] + 1
		if c > 0xffff {
			x.offsets[i+1]++
		}
	}
	return x
}

// Charge every backtracking step, including failed search positions. This
// also bounds exponential expressions and repeated empty alternatives.
func (x *webMatcher) tick() {
	x.m.Instructions++
	if x.m.Instructions > x.m.limits.MaxInstructions {
		panic(ErrInstructionLimit)
	}
}
func (x *webMatcher) group(alts [][]webAtom, p, dir int, caps []webSpan, next webNext) bool {
	for _, seq := range alts {
		if x.sequence(seq, p, dir, caps, next) {
			return true
		}
	}
	return false
}
func (x *webMatcher) at(p int) rune {
	if p < 0 || p >= len(x.text) {
		return -1
	}
	return x.text[p]
}
func (x *webMatcher) sequence(seq []webAtom, p, dir int, caps []webSpan, next webNext) bool {
	x.tick()
	if len(seq) == 0 {
		return next(p, caps)
	}
	x.depth++
	defer func() { x.depth-- }()
	if x.depth > 2048 {
		panic(ErrInstructionLimit)
	}
	a := seq[0]
	if dir == 1 {
		seq = seq[1:]
	} else {
		a = seq[len(seq)-1]
		seq = seq[:len(seq)-1]
	}
	rest := func(pos int, cs []webSpan) bool { return x.sequence(seq, pos, dir, cs, next) }
	if a.test != nil {
		n := 0
		for n < a.max {
			if a.lazy && n >= a.min && rest(p, caps) {
				return true
			}
			i := p
			if dir < 0 {
				i--
			}
			if i < 0 || i >= len(x.text) || !a.test(x.text[i]) {
				return !a.lazy && n >= a.min && x.backtrack(rest, p, dir, n-a.min, caps)
			}
			x.tick()
			p += dir
			n++
		}
		if a.lazy {
			return rest(p, caps)
		}
		return x.backtrack(rest, p, dir, n-a.min, caps)
	}
	var repeat func(int, int, []webSpan) bool
	repeat = func(pos, n int, cs []webSpan) bool {
		x.tick()
		if n > 2048 {
			panic(ErrInstructionLimit)
		}
		if a.lazy && n >= a.min && rest(pos, cs) {
			return true
		}
		if n < a.max {
			step := func(q int, group []webSpan) bool {
				if q == pos && n >= a.min {
					return false
				}
				if a.max == 1 {
					return rest(q, group)
				}
				return repeat(q, n+1, group)
			}
			if x.atom(a, pos, dir, cs, step) {
				return true
			}
		}
		return !a.lazy && n >= a.min && rest(pos, cs)
	}
	return repeat(p, 0, caps)
}
func (x *webMatcher) backtrack(rest webNext, p, dir, n int, caps []webSpan) bool {
	for ; n >= 0; n-- {
		if rest(p, caps) {
			return true
		}
		p -= dir
	}
	return false
}
func (x *webMatcher) atom(a webAtom, p, dir int, caps []webSpan, next webNext) bool {
	switch a.kind {
	case '^':
		return (p == 0 || strings.Contains(x.re.flags, "m") && webLine(x.at(p-1))) && next(p, caps)
	case '$':
		return (p == len(x.text) || strings.Contains(x.re.flags, "m") && webLine(x.at(p))) && next(p, caps)
	case 'b', 'B':
		return (webWord(x.at(p-1)) != webWord(x.at(p))) == (a.kind == 'b') && next(p, caps)
	case '\\':
		n, _ := strconv.Atoi(a.ref)
		if n == 0 {
			for i, name := range x.re.names {
				if name == a.ref && caps[i].start >= 0 {
					n = i
					break
				}
			}
		}
		if n == 0 || n >= len(caps) || caps[n].start < 0 {
			return next(p, caps)
		}
		span := caps[n]
		length := span.end - span.start
		q := p + dir*length
		if q < 0 || q > len(x.text) {
			return false
		}
		for i, c := range x.text[span.start:span.end] {
			x.tick()
			d := x.text[min(p, q)+i]
			if c != d && (!strings.Contains(x.re.flags, "i") || webFold(c, x.re.unicode) != webFold(d, x.re.unicode)) {
				return false
			}
		}
		return next(q, caps)
	}
	if a.last > a.first {
		x.m.charge(len(caps) * 16)
		caps = slices.Clone(caps)
		for i := a.first; i < a.last; i++ {
			caps[i] = webSpan{-1, -1}
		}
	}
	if a.kind == '(' {
		return x.group(a.group, p, dir, caps, func(q int, cs []webSpan) bool {
			if a.capture != 0 {
				cs[a.capture] = webSpan{min(p, q), max(p, q)}
			}
			return next(q, cs)
		})
	}
	d := 1
	if a.kind == '<' || a.kind == '>' {
		d = -1
	}
	matched := x.group(a.group, p, d, caps, func(_ int, cs []webSpan) bool { caps = cs; return true })
	return matched == (a.kind == '=' || a.kind == '<') && next(p, caps)
}
func (x *webMatcher) find(start int, sticky bool) []webSpan {
	cs := make([]webSpan, len(x.re.names))
	for i := range cs {
		cs[i] = webSpan{-1, -1}
	}
	for p := start; p <= len(x.text); p++ {
		if x.group(x.re.choices, p, 1, cs, func(end int, c []webSpan) bool { cs = c; cs[0] = webSpan{p, end}; return true }) {
			return cs
		}
		if sticky {
			break
		}
	}
	return nil
}
func (x *webMatcher) cursor(index float64) int {
	if index > float64(x.offsets[len(x.text)]) {
		return len(x.text) + 1
	}
	if !(index > 0) {
		return 0
	}
	i, exact := slices.BinarySearch(x.offsets, int(index))
	if !exact {
		i--
	}
	return i
}
func (x *webMatcher) part(span webSpan) value {
	if span.start < 0 {
		return value{}
	}
	x.m.charge(4 * (span.end - span.start))
	return str(webFromRunes(x.text[span.start:span.end]))
}
func (x *webMatcher) result(cs []webSpan) value {
	m := x.m
	if cs == nil {
		return value{K: "null"}
	}
	result := m.array(make([]value, len(cs)))
	o := m.Heap[result.R]
	indices := strings.Contains(x.re.flags, "d")
	var groups, idx, idxGroups value
	if indices {
		idx = m.array(make([]value, len(cs)))
	}
	for i, span := range cs {
		v := x.part(span)
		o.Items[i] = v
		var pair value
		if indices && span.start >= 0 {
			pair = m.array([]value{num(float64(x.offsets[span.start])), num(float64(x.offsets[span.end]))})
			m.Heap[idx.R].Items[i] = pair
		}
		if name := x.re.names[i]; name != "" {
			if groups.R == 0 {
				groups = m.alloc("object")
				m.Heap[groups.R].Proto = value{K: "null"}
				if indices {
					idxGroups = m.alloc("object")
					m.Heap[idxGroups.R].Proto = value{K: "null"}
				}
			}
			if span.start >= 0 || !m.has(groups, name) {
				m.set(groups, name, v)
				if indices {
					m.set(idxGroups, name, pair)
				}
			}
		}
	}
	o.put("index", num(float64(x.offsets[cs[0].start])))
	o.put("input", str(x.input))
	o.put("groups", groups)
	if indices {
		m.Heap[idx.R].put("groups", idxGroups)
		o.put("indices", idx)
	}
	return result
}
