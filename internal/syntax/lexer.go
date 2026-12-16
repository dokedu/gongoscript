package syntax

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

type token struct {
	pos        int
	kind, text string
	line       int
}

type lexer struct {
	size, pos int
	src       string
	line      int
	tokens    []token
}

func (l *lexer) take(s string) bool {
	if strings.HasPrefix(l.src, s) {
		l.src = l.src[len(s):]
		return true
	}
	return false
}

func (l *lexer) add(kind, text string) {
	if len(l.tokens) >= 100000 {
		panic("token limit exceeded")
	}
	l.tokens = append(l.tokens, token{l.pos, kind, text, l.line})
}

func (l *lexer) quoted(q byte, depth int) {
	var buf strings.Builder
	for len(l.src) > 0 {
		if q == '`' && l.take("${") {
			l.add("string", jsstring.Normalize(buf.String()))
			buf.Reset()
			l.add("+", "+")
			l.add("interpolation", "")
			l.add("(", "(")
			l.scan(depth+1, true)
			l.add(")", ")")
			l.add("+", "+")
			continue
		}
		before := l.src
		ch := l.src[0]
		l.src = l.src[1:]
		if ch == q {
			l.add("string", jsstring.Normalize(buf.String()))
			return
		}
		if ch == '\n' {
			l.line++
			if q != '`' {
				panic("newline in string")
			}
		}
		if ch == '\\' {
			if l.take("0") {
				buf.WriteByte(0)
				continue
			}
			if l.take("u") {
				count := 4
				brace := l.take("{")
				if brace {
					count = strings.IndexByte(l.src, '}')
				}
				if count < 1 || count > len(l.src) {
					panic("invalid unicode escape")
				}
				code, err := strconv.ParseUint(l.src[:count], 16, 32)
				if err != nil || code > 0x10ffff {
					panic("invalid unicode escape")
				}
				if code >= 0xd800 && code <= 0xdfff {
					buf.WriteString(jsstring.Decode([]uint16{uint16(code)}))
				} else {
					buf.WriteRune(rune(code))
				}
				l.src = l.src[count:]
				if brace {
					l.src = l.src[1:]
				}
				continue
			}
			if l.take("/") {
				buf.WriteByte('/')
				continue
			}
			if l.take("`") {
				buf.WriteByte('`')
				continue
			}
			if l.take("$") {
				buf.WriteByte('$')
				continue
			}
			r, _, tail, err := strconv.UnquoteChar(before, func() byte {
				if q == '`' {
					return '"'
				}
				return q
			}())
			if err != nil {
				panic("invalid string escape")
			}
			buf.WriteRune(r)
			l.src = tail
		} else {
			buf.WriteByte(ch)
		}
	}
	if q == '`' {
		panic(incomplete("unterminated template"))
	}
	panic("unterminated string")
}

func digit(b byte) bool { return b >= '0' && b <= '9' }
func (l *lexer) scan(depth int, template bool) {
	if depth > 256 {
		panic("template nesting limit")
	}
	braces := 0
	for len(l.src) > 0 {
		l.pos = l.size - len(l.src)
		s := l.src
		b := s[0]
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case unicode.IsSpace(r):
			if b == '\n' {
				l.line++
			}
			l.src = s[size:]
		case l.take("//"):
			i := strings.IndexByte(l.src, '\n')
			if i < 0 {
				l.src = ""
			} else {
				l.src = l.src[i:]
			}
		case l.take("/*"):
			i := strings.Index(l.src, "*/")
			if i < 0 {
				panic(incomplete("unterminated comment"))
			}
			l.line += strings.Count(l.src[:i], "\n")
			l.src = l.src[i+2:]
		case b == '/' && l.expressionStart():
			l.regexpLiteral()
		case b == '"' || b == '\'' || b == '`':
			l.src = s[1:]
			if b == '`' && !l.expressionStart() {
				l.tagged(depth)
				continue
			}
			if b == '`' {
				l.add("(", "(")
			}
			l.quoted(b, depth)
			if b == '`' {
				l.add(")", ")")
			}
		case b == '0' && len(s) >= 3 && strings.ContainsRune("xXoObB", rune(s[1])):
			i := 2
			for i < len(s) && strings.ContainsRune("0123456789abcdefABCDEF_", rune(s[i])) {
				i++
			}
			z, ok := new(big.Int).SetString(s[:i], 0)
			if !ok {
				panic("invalid numeric literal")
			}
			kind := "number"
			if i < len(s) && s[i] == 'n' {
				i++
				kind = "bigint"
			}
			l.add(kind, z.String())
			l.src = s[i:]
		case digit(b) || b == '.' && len(s) > 1 && digit(s[1]):
			i := 0
			for i < len(s) && digit(s[i]) {
				i++
			}
			if i < len(s) && s[i] == '.' {
				i++
				for i < len(s) && digit(s[i]) {
					i++
				}
			}
			if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
				i++
				if i < len(s) && (s[i] == '+' || s[i] == '-') {
					i++
				}
				for i < len(s) && digit(s[i]) {
					i++
				}
			}
			for i < len(s) && s[i] == '_' && i+1 < len(s) && digit(s[i+1]) {
				i++
				for i < len(s) && digit(s[i]) {
					i++
				}
			}
			numeric := strings.ReplaceAll(s[:i], "_", "")
			if _, e := strconv.ParseFloat(numeric, 64); e != nil {
				panic("invalid number")
			}
			if i < len(s) && s[i] == 'n' {
				l.add("bigint", numeric)
				i++
			} else {
				l.add("number", numeric)
			}
			l.src = s[i:]
		case unicode.IsLetter(r) || b == '_' || b == '$':
			i := size
			for i < len(s) {
				r, size = utf8.DecodeRuneInString(s[i:])
				if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$' {
					break
				}
				i += size
			}
			if strings.HasPrefix(s[i:], "\\u") && len(s) >= i+6 {
				n, e := strconv.ParseUint(s[i+2:i+6], 16, 16)
				if e != nil {
					panic("invalid identifier")
				}
				l.src = s[:i] + string(rune(n)) + s[i+6:]
				continue
			}
			l.add("id", s[:i])
			l.src = s[i:]
		default:
			if b == '}' && template && braces == 0 {
				l.src = s[1:]
				return
			}
			if b == '{' {
				braces++
			} else if b == '}' {
				braces--
			}
			matched := false
			for _, op := range []string{"??=", "&&=", "||=", "**=", ">>>", "<<", ">>", "...", "?.", "===", "!==", "=>", "==", "!=", "<=", ">=", "++", "--", "+=", "-=", "*=", "/=", "%=", "&&", "||", "??", "**"} {
				if l.take(op) {
					l.add(op, op)
					matched = true
					break
				}
			}
			if !matched {
				if !strings.ContainsRune("(){}[],;.:?+-*/%!=<>&|^~#", r) {
					panic(fmt.Sprintf("unexpected %q", r))
				}
				l.add(s[:1], s[:1])
				l.src = s[1:]
			}
		}
	}
	if template {
		panic(incomplete("unterminated template expression"))
	}
}
func (l *lexer) expressionStart() bool {
	if len(l.tokens) == 0 {
		return true
	}
	last := l.tokens[len(l.tokens)-1]
	switch last.kind {
	case "id":
		switch last.text {
		case "return", "throw", "yield", "await", "case", "of", "typeof", "void", "new", "in", "instanceof":
			return true
		}
		return false
	case ")", "]", "}", "string", "number", "bigint", "++", "--", "templateEnd":
		return false
	}
	return true
}

func (l *lexer) regexpLiteral() {
	s := l.src
	class := false
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\n', '\r':
			panic("unterminated regexp")
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if class {
				continue
			}
			end := i + 1
			for end < len(s) && s[end] >= 'a' && s[end] <= 'z' {
				end++
			}
			l.add("regexp", s[1:i])
			l.add("flags", s[i+1:end])
			l.src = s[end:]
			return
		}
	}
	panic("unterminated regexp")
}

// A tagged template exposes the exact spelling as well as the cooked value.
// Invalid escapes leave the corresponding cooked entry undefined.
func (l *lexer) tagged(depth int) {
	l.add("tag", "")
	for {
		i := 0
		for i < len(l.src) && l.src[i] != '`' && !strings.HasPrefix(l.src[i:], "${") {
			if l.src[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(l.src) {
			panic(incomplete("unterminated template"))
		}
		raw := l.src[:i]
		l.add("raw", raw)
		func() {
			defer func() {
				if recover() != nil {
					l.add("invalid", "")
				}
			}()
			sub := lexer{src: raw + "`"}
			sub.quoted('`', depth)
			l.add("cooked", sub.tokens[0].text)
		}()
		l.line += strings.Count(raw, "\n")
		l.src = l.src[i:]
		if l.take("`") {
			l.add("templateEnd", "")
			return
		}
		l.take("${")
		l.add("(", "(")
		l.scan(depth+1, true)
		l.add(")", ")")
	}
}
