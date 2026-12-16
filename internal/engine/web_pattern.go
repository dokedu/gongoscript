package engine

import (
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

// JavaScript regexps can consume lone UTF-16 units, refer back to a
// capture, and run assertions backwards. Go's regexp cannot represent
// those operations. Parse them into ordered alternatives of quantified
// atoms. Capture numbers are assigned in source order, even in lookbehind.
type webRE struct {
	src           []rune
	pos, depth    int
	flags         string
	unicode, sets bool
	names         []string
	refs          []string
	choices       [][]webAtom
}

type webPredicate func(rune) bool
type webAtom struct {
	kind                 rune
	test                 webPredicate
	group                [][]webAtom
	capture, first, last int
	ref                  string
	min, max             int
	lazy                 bool
}
type webSyntax string

func webBad(msg string) { panic(webSyntax(msg)) }
func webCompile(s, flags string) (re *webRE, msg string) {
	defer func() {
		if e := recover(); e != nil {
			if problem, ok := e.(webSyntax); ok {
				msg = string(problem)
				re = nil
			} else {
				panic(e)
			}
		}
	}()
	u := strings.ContainsAny(flags, "uv")
	re = &webRE{src: webRunes(s, u), flags: flags, unicode: u, sets: strings.Contains(flags, "v"), names: []string{""}}
	re.choices = re.parse()
	if re.peek() != -1 {
		webBad("unmatched parentheses")
	}
	for _, name := range re.refs {
		if n, e := strconv.Atoi(name); e == nil {
			if n >= len(re.names) && u {
				webBad("invalid backreference for Unicode pattern")
			}
			continue
		}
		if !re.hasName(name) {
			webBad(`invalid \k<> named backreference`)
		}
	}
	return re, ""
}
func (r *webRE) hasName(s string) bool {
	for _, n := range r.names {
		if n == s {
			return true
		}
	}
	return false
}
func (r *webRE) peek() rune {
	if r.pos >= len(r.src) {
		return -1
	}
	return r.src[r.pos]
}
func (r *webRE) next() rune {
	c := r.peek()
	if c >= 0 {
		r.pos++
	}
	return c
}
func (r *webRE) eat(c rune) bool {
	if r.peek() != c {
		return false
	}
	r.next()
	return true
}
func (r *webRE) enter() {
	r.depth++
	if r.depth > 128 {
		webBad("regular expression too large")
	}
}
func (r *webRE) digits() int {
	start := r.pos
	n := 0
	for r.peek() >= '0' && r.peek() <= '9' {
		n = min(math.MaxInt32, n*10+int(r.next()-'0'))
	}
	if start == r.pos {
		return -1
	}
	return n
}
func (r *webRE) quant() (int, int, bool) {
	switch r.peek() {
	case '*':
		r.next()
		return 0, math.MaxInt32, true
	case '+':
		r.next()
		return 1, math.MaxInt32, true
	case '?':
		r.next()
		return 0, 1, true
	case '{':
		save := r.pos
		r.next()
		a := r.digits()
		b := a
		if r.eat(',') {
			b = r.digits()
			if b < 0 {
				b = math.MaxInt32
			}
		}
		if a < 0 || !r.eat('}') {
			if r.unicode {
				webBad("incomplete {} quantifier for Unicode pattern")
			}
			r.pos = save
			break
		}
		if b < a {
			webBad("numbers out of order in {} quantifier")
		}
		return a, b, true
	}
	return 1, 1, false
}

func webLine(c rune) bool { return c == '\n' || c == '\r' || c == 0x2028 || c == 0x2029 }
func webWord(c rune) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
func webFold(c rune, u bool) rune {
	if u && c == 'K' {
		return 'K'
	}
	x := unicode.ToUpper(c)
	if !u && c >= 128 && x < 128 {
		return c
	}
	return x
}
func (r *webRE) literal(c rune) webPredicate {
	if !strings.Contains(r.flags, "i") {
		return func(x rune) bool { return x == c }
	}
	u := r.unicode
	return func(x rune) bool { return webFold(x, u) == webFold(c, u) }
}
func (r *webRE) parse() [][]webAtom {
	r.enter()
	defer func() { r.depth-- }()
	var alts [][]webAtom
	for {
		var seq []webAtom
		seen := map[string]bool{}
		for r.peek() != -1 && r.peek() != ')' && r.peek() != '|' {
			if _, _, ok := r.quant(); ok {
				webBad("nothing to repeat")
			}
			a := webAtom{first: len(r.names)}
			c := r.next()
			switch c {
			case '(':
				a.kind = '('
				capture := true
				before := r.flags
				name := ""
				if r.eat('?') {
					capture = false
					switch {
					case r.eat(':'):
					case r.eat('='):
						a.kind = '='
					case r.eat('!'):
						a.kind = '!'
					case r.eat('<'):
						if r.eat('=') {
							a.kind = '<'
						} else if r.eat('!') {
							a.kind = '>'
						} else {
							name = r.groupName()
							capture = true
						}
					case strings.ContainsRune("ims-", r.peek()):
						disabled := false
						used := ""
						for !r.eat(':') {
							ch := r.next()
							if ch == '-' && !disabled {
								disabled = true
								continue
							}
							if !strings.ContainsRune("ims", ch) || strings.ContainsRune(used, ch) {
								webBad("invalid regular expression modifier")
							}
							used += string(ch)
							if disabled {
								r.flags = strings.ReplaceAll(r.flags, string(ch), "")
							} else {
								r.flags += string(ch)
							}
						}
						if used == "" {
							webBad("invalid regular expression modifier")
						}
					default:
						webBad("unrecognized character after (?")
					}
				}
				if capture {
					a.capture = len(r.names)
					r.names = append(r.names, name)
				}
				a.group = r.parse()
				if !r.eat(')') {
					webBad("missing )")
				}
				r.flags = before
				local := map[string]bool{}
				for _, n := range r.names[a.first:] {
					if n != "" {
						if seen[n] || n == name && local[n] {
							webBad("duplicate group specifier name")
						}
						local[n] = true
					}
				}
				for n := range local {
					seen[n] = true
				}
			case '[':
				a.test = r.class()
			case '^', '$':
				a.kind = c
			case '.':
				all := strings.Contains(r.flags, "s")
				a.test = func(x rune) bool { return all || !webLine(x) }
			case '\\':
				switch p := r.peek(); {
				case p == 'b' || p == 'B':
					a.kind = r.next()
				case p >= '1' && p <= '9':
					a.kind = '\\'
					a.ref = strconv.Itoa(r.digits())
					r.refs = append(r.refs, a.ref)
				case p == 'k' && (r.unicode || strings.Contains(string(r.src), "(?<")):
					r.next()
					if !r.eat('<') || !strings.ContainsRune(string(r.src[r.pos:]), '>') {
						if r.unicode {
							webBad("invalid escaped character for Unicode pattern")
						}
						webBad(`invalid \k<> named backreference`)
					}
					a.kind = '\\'
					a.ref = r.groupName()
					r.refs = append(r.refs, a.ref)
				default:
					_, a.test = r.escape(false)
				}
			default:
				if (c == ']' || c == '}') && r.unicode {
					webBad("unmatched ] or } bracket for Unicode pattern")
				}
				a.test = r.literal(c)
			}
			a.last = len(r.names)
			var quantified bool
			a.min, a.max, quantified = r.quant()
			if quantified {
				if strings.ContainsRune("^$bB", a.kind) || r.unicode && (a.kind == '=' || a.kind == '!') {
					webBad("nothing to repeat")
				}
				if a.kind == '<' || a.kind == '>' {
					webBad("invalid quantifier")
				}
				a.lazy = r.eat('?')
			}
			seq = append(seq, a)
		}
		alts = append(alts, seq)
		if !r.eat('|') {
			break
		}
	}
	return alts
}
func (r *webRE) groupName() string {
	var b strings.Builder
	for r.peek() != -1 && r.peek() != '>' {
		c := r.next()
		if c == '\\' && r.eat('u') {
			c = r.hex('u', true)
		}
		if utf16.IsSurrogate(c) && utf16.IsSurrogate(r.peek()) {
			if cp := utf16.DecodeRune(c, r.peek()); cp != unicode.ReplacementChar {
				c = cp
				r.next()
			}
		}
		if !unicode.IsLetter(c) && c != '_' && c != '$' && !(b.Len() > 0 && unicode.IsDigit(c)) {
			webBad("invalid group specifier name")
		}
		b.WriteRune(c)
	}
	if !r.eat('>') || b.Len() == 0 {
		webBad("invalid group specifier name")
	}
	return b.String()
}
func (r *webRE) hex(c rune, u bool) rune {
	start := r.pos
	n := 4
	if c == 'x' {
		n = 2
	}
	if c == 'u' && u && r.eat('{') {
		start = r.pos
		for r.peek() != -1 && r.peek() != '}' {
			r.next()
		}
		v, e := strconv.ParseUint(string(r.src[start:r.pos]), 16, 32)
		if !r.eat('}') || e != nil || v > 0x10ffff {
			webBad(`invalid Unicode code point \u{} escape`)
		}
		return rune(v)
	}
	if start+n <= len(r.src) {
		v, e := strconv.ParseUint(string(r.src[start:start+n]), 16, 16)
		if e == nil {
			r.pos += n
			if u && v >= 0xd800 && v <= 0xdbff && r.pos+6 <= len(r.src) && r.src[r.pos] == '\\' && r.src[r.pos+1] == 'u' {
				lo, e := strconv.ParseUint(string(r.src[r.pos+2:r.pos+6]), 16, 16)
				if e == nil && lo >= 0xdc00 && lo <= 0xdfff {
					r.pos += 6
					return utf16.DecodeRune(rune(v), rune(lo))
				}
			}
			return rune(v)
		}
	}
	if u {
		if c == 'u' {
			webBad(`invalid Unicode \u escape`)
		}
		webBad("invalid escaped character for Unicode pattern")
	}
	return c
}

func (r *webRE) escape(class bool) (rune, webPredicate) {
	c := r.next()
	switch c {
	case -1:
		webBad(`\ at end of pattern`)
	case 'd', 'D', 's', 'S', 'w', 'W':
		return -1, func(x rune) bool {
			var yes bool
			switch unicode.ToLower(c) {
			case 'd':
				yes = x >= '0' && x <= '9'
			case 's':
				yes = unicode.IsSpace(x) || x == 0xfeff
			case 'w':
				yes = webWord(x)
			}
			return yes != unicode.IsUpper(c)
		}
	case 'b':
		c = '\b'
	case 'n':
		c = '\n'
	case 't':
		c = '\t'
	case 'r':
		c = '\r'
	case 'v':
		c = '\v'
	case 'f':
		c = '\f'
	case '0':
		if r.unicode && r.peek() >= '0' && r.peek() <= '9' {
			webBad("invalid octal escape for Unicode pattern")
		}
		c = 0
	case 'c':
		if p := r.peek(); p >= 'a' && p <= 'z' || p >= 'A' && p <= 'Z' {
			c = r.next() % 32
		} else if r.unicode {
			if p >= '0' && p <= '9' {
				webBad(`invalid \c escape for Unicode pattern`)
			}
			webBad("invalid escaped character for Unicode pattern")
		}
	case 'u', 'x':
		c = r.hex(c, r.unicode)
	case 'p', 'P':
		if !r.unicode {
			break
		}
		if !r.eat('{') {
			webBad("invalid property expression")
		}
		start := r.pos
		for r.peek() != -1 && r.peek() != '}' {
			r.next()
		}
		name := string(r.src[start:r.pos])
		if !r.eat('}') {
			webBad("invalid property expression")
		}
		if name == "RGI_Emoji" && r.sets {
			return -1, func(x rune) bool { return x >= 0x1f000 && x <= 0x1faff }
		}
		table := unicode.Categories[name]
		if table == nil {
			table = unicode.Properties[name]
		}
		if _, script, ok := strings.Cut(name, "="); ok && strings.HasPrefix(name, "Script") {
			table = unicode.Scripts[script]
		}
		if table == nil {
			webBad("invalid property expression")
		}
		return -1, func(x rune) bool { return unicode.Is(table, x) != (c == 'P') }
	default:
		if c == 'k' && class && strings.Contains(string(r.src), "(?<") {
			webBad(`invalid \k<> named backreference`)
		}
		if r.unicode && !strings.ContainsRune(`^$\.*+?()[]{}|/`, c) && !(class && c == '-') {
			webBad("invalid escaped character for Unicode pattern")
		}
	}
	return c, r.literal(c)
}

func (r *webRE) classAtom(neg bool) (rune, webPredicate) {
	if r.sets && r.eat('[') {
		return -1, r.class()
	}
	c := r.next()
	if c == '\\' {
		if r.sets && r.eat('q') {
			if !r.eat('{') {
				webBad("invalid class set character")
			}
			start := r.pos
			for r.peek() != -1 && r.peek() != '}' {
				r.next()
			}
			chars := string(r.src[start:r.pos])
			if neg && r.pos-start > 1 {
				webBad("negated class set may contain strings")
			}
			if !r.eat('}') {
				webBad("invalid class set character")
			}
			return -1, func(x rune) bool { return strings.ContainsRune(chars, x) }
		}
		return r.escape(true)
	}
	if r.sets && strings.ContainsRune("(){}|/-", c) {
		webBad("invalid class set character")
	}
	return c, r.literal(c)
}
func (r *webRE) class() webPredicate {
	r.enter()
	defer func() { r.depth-- }()
	neg := r.eat('^')
	var tests []webPredicate
	var ops []rune
	for r.peek() != -1 && r.peek() != ']' {
		op := '|'
		if r.sets && r.pos+1 < len(r.src) && (r.peek() == '&' || r.peek() == '-') && r.src[r.pos+1] == r.peek() {
			op = r.next()
			r.next()
			if len(tests) == 0 || r.peek() == ']' || r.peek() == op || r.peek() == -1 {
				webBad("invalid class set character")
			}
		}
		lo, t := r.classAtom(neg)
		if r.peek() == '-' && r.pos+1 < len(r.src) && r.src[r.pos+1] != ']' && !(r.sets && r.src[r.pos+1] == '-') {
			r.next()
			hi, t2 := r.classAtom(neg)
			if lo < 0 || hi < 0 {
				if r.unicode {
					webBad("invalid range in character class for Unicode pattern")
				}
				t1 := t
				t = func(x rune) bool { return x == '-' || t1(x) || t2(x) }
			} else {
				if lo > hi {
					webBad("range out of order in character class")
				}
				fold := strings.Contains(r.flags, "i")
				t = func(x rune) bool {
					return lo <= x && x <= hi || fold && (lo <= unicode.ToLower(x) && unicode.ToLower(x) <= hi || lo <= unicode.ToUpper(x) && unicode.ToUpper(x) <= hi)
				}
			}
		}
		tests = append(tests, t)
		ops = append(ops, op)
	}
	if !r.eat(']') {
		webBad("missing terminating ] for character class")
	}
	return func(x rune) bool {
		ok := false
		for i, test := range tests {
			switch ops[i] {
			case '&':
				ok = ok && test(x)
			case '-':
				ok = ok && !test(x)
			default:
				ok = ok || test(x)
			}
		}
		return ok != neg
	}
}
