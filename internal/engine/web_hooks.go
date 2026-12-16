package engine

import (
	"crypto/rand"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

// Only serializable state lives on the heap. Compiled regex programs are
// transient; snapshots retain the source, flags and UTF-16 cursor.
type webData struct {
	Pattern, Flags  string
	LastIndex, Time float64
	Pairs           [][2]string
	Href            string
	Related         value
	Prototype       string
}

func (m *machine) initWeb(root *object) {
	for _, name := range strings.Fields("RegExp Date URL URLSearchParams Headers URIError encodeURI encodeURIComponent decodeURI decodeURIComponent structuredClone __webInstall __webReplace __webMatches __webSub __webCompare __webCoerce") {
		root.put(name, native(name))
	}
	for _, name := range strings.Fields("RegExp Date URL URLSearchParams Headers") {
		ctor := root.Props[name]
		ctor.R = m.alloc("object").R
		root.put(name, ctor)
		p := m.alloc("object")
		m.Heap[p.R].Web = &webData{Prototype: name}
		root.put("__webProto"+name, p)
	}
	c := m.alloc("object")
	for _, k := range []string{"randomUUID", "getRandomValues"} {
		m.Heap[c.R].put(k, native("crypto."+k))
	}
	m.Heap[c.R].hidden("Symbol.toStringTag", str("Crypto"))
	root.put("crypto", c)
}

func (m *machine) webNew(class string) value {
	v := m.alloc("object")
	o := m.Heap[v.R]
	o.Class = class
	o.Web = &webData{}
	o.Proto = m.Heap[1].Props["__webProto"+class]
	return v
}
func (m *machine) webConstructor(name string) bool {
	switch name {
	case "RegExp", "Date", "URL", "URLSearchParams", "Headers", "URIError":
		return true
	}
	return false
}

func (m *machine) webClass(v value) string {
	if v.K == "object" {
		return m.Heap[v.R].Class
	}
	return ""
}

func webIn(k, fields string) bool {
	return k != "" && !strings.Contains(k, " ") && strings.Contains(" "+fields+" ", " "+k+" ")
}

func (m *machine) webGet(v value, k string) (value, bool) {
	root := m.Heap[1].Props
	switch v.K {
	case "native":
		if k == "prototype" && m.webConstructor(v.S) && v.S != "URIError" {
			return root["__webProto"+v.S], true
		}
		switch v.S {
		case "Date":
			if k == "length" {
				return num(7), true
			}
			if webIn(k, "UTC parse now") {
				return native("Date." + k), true
			}
		case "String":
			if k == "raw" {
				return native("String.raw"), true
			}
			if k == "fromCharCode" || k == "fromCodePoint" {
				return native("webstr." + k), true
			}
		case "RegExp":
			if k == "escape" {
				return native("RegExp.escape"), true
			}
		case "URL":
			if k == "parse" || k == "canParse" {
				return native("URL." + k), true
			}
		}
	case "string":
		switch k {
		case "replace", "replaceAll", "match", "matchAll", "search", "localeCompare":
			return root["__web"+k], true
		case "Symbol.iterator", "indexOf", "lastIndexOf", "includes", "startsWith", "endsWith", "slice", "substr", "substring", "split", "charAt", "at", "charCodeAt", "codePointAt", "padStart", "padEnd", "repeat", "normalize", "toWellFormed", "isWellFormed", "concat", "toUpperCase", "toLowerCase", "toLocaleUpperCase", "toLocaleLowerCase", "trim", "trimEnd", "trimStart":
			return native("webstr." + k), true
		}
	case "object":
		o := m.Heap[v.R]
		w := o.Web
		class := o.Class
		proto := w != nil && w.Prototype != ""
		if proto {
			class = w.Prototype
		}
		if w == nil {
			if o.Proto.R == 0 {
				return value{}, false
			}
			p := m.Heap[o.Proto.R].Web
			if p == nil || p.Prototype == "" {
				return value{}, false
			}
			class = p.Prototype
		}
		if k == "constructor" && class != "" {
			return root[class], true
		}
		switch class {
		case "Date":
			if webDateMethod(k) {
				return native("Date." + k), true
			}
		case "RegExp":
			if webIn(k, "test exec toString") {
				return native("RegExp." + k), true
			}
			if webIn(k, "source flags lastIndex global sticky multiline ignoreCase unicode unicodeSets dotAll hasIndices") {
				if proto && k != "lastIndex" {
					switch k {
					case "source":
						return str("(?:)"), true
					case "flags":
						return str(""), true
					}
					return value{}, true
				}
				if !proto && w != nil {
					return webRegProp(w, k), true
				}
				m.webReceiver(class, k, v)
			}
		case "URL":
			if webIn(k, "toString toJSON") {
				return native("URL." + k), true
			}
			if webIn(k, webURLKeys) {
				if w == nil || proto {
					m.webReceiver(class, k, v)
				}
				x := m.webURLProp(w, k)
				if k == "searchParams" {
					m.Heap[x.R].Web.Related = v
				}
				return x, true
			}
		case "Headers", "URLSearchParams":
			if k == "size" && class == "URLSearchParams" {
				if w == nil || proto {
					m.webReceiver(class, k, v)
				}
				return num(float64(len(w.Pairs))), true
			}
			if k == "forEach" {
				return root["__webEach"], true
			}
			if webIn(k, "Symbol.iterator get set has append delete entries keys values") || class == "Headers" && k == "getSetCookie" || class == "URLSearchParams" && webIn(k, "getAll sort toString") {
				return native(class + "." + k), true
			}
		}
	}
	return value{}, false
}

func (m *machine) webReceiver(class, k string, v value) {
	m.fail("TypeError", class+".prototype."+k+" called on incompatible receiver "+m.webDescribe(v)+".")
}
func (m *machine) webDescribe(v value) string {
	switch v.K {
	case "object":
		if c := m.webClass(v); c != "" {
			return "a " + c
		}
		return "a data object"
	case "array":
		return "an array"
	case "closure", "native":
		return "a function"
	case "":
		return "undefined"
	case "null":
		return "null"
	}
	return "a " + v.K
}

func (m *machine) webSet(v value, k string, x value) bool {
	o := m.Heap[v.R]
	w := o.Web
	if w == nil {
		return false
	}
	c := o.Class
	if w.Prototype != "" {
		c = w.Prototype
	}
	switch c {
	case "URL":
		if !webIn(k, webURLKeys) {
			return false
		}
		if k != "origin" && k != "searchParams" && o.Class == "URL" {
			m.webURLSet(w, k, m.stringify(x))
			return true
		}
	case "RegExp":
		if !webIn(k, "source flags lastIndex global sticky multiline ignoreCase unicode unicodeSets dotAll hasIndices") {
			return false
		}
		if k == "lastIndex" && o.Class == "RegExp" {
			w.LastIndex = x.number()
			return true
		}
	case "URLSearchParams":
		if k != "size" {
			return false
		}
	default:
		return false
	}
	if w.Prototype != "" {
		c = "data object"
	}
	m.fail("TypeError", fmt.Sprintf("Cannot set property '%s' of a %s which has only a getter.", k, c))
	return true
}

func (m *machine) webString(v value) (string, bool) {
	if v.K != "object" || m.Heap[v.R].Web == nil {
		return "", false
	}
	w := m.Heap[v.R].Web
	if w.Prototype == "RegExp" {
		return "/(?:)/", true
	}
	switch m.webClass(v) {
	case "Date":
		return webDateFormat(w.Time, "toString"), true
	case "RegExp":
		return "/" + webSource(w.Pattern) + "/" + w.Flags, true
	case "URL":
		return w.Href, true
	case "Headers":
		return "[object Headers]", true
	case "URLSearchParams":
		return webQuery(w.Pairs), true
	}
	return "", false
}

func (m *machine) webJSON(v value) (value, bool) {
	switch m.webClass(v) {
	case "Date":
		return m.webDate("toJSON", v, nil), true
	case "URL":
		return str(m.Heap[v.R].Web.Href), true
	case "Headers":
		out := m.alloc("object")
		for _, p := range m.Heap[v.R].Web.Pairs {
			m.set(out, p[0], str(p[1]))
		}
		return out, true
	}
	return value{}, false
}

func (m *machine) webBuiltin(name string, self value, args []value) (value, bool) {
	a, b := arg(args, 0), arg(args, 1)
	if name == "__webInstall" {
		m.webInstall()
		return value{}, true
	}
	if k, ok := strings.CutPrefix(name, "webget."); ok {
		x, _ := m.webGet(self, k)
		return x, true
	}
	if k, ok := strings.CutPrefix(name, "webset."); ok {
		m.webSet(self, k, a)
		return a, true
	}
	if strings.HasPrefix(name, "webstr.") {
		return m.webStr(name[7:], self, args), true
	}
	if m.webConstructor(name) {
		var ins instruction
		if pc := m.Tasks[0].frame().PC; pc > 0 {
			ins = m.instruction(pc - 1)
		}
		construct := ins.op == opNew || ins.op == opSpreadCall && ins.name == "new"
		switch name {
		case "URIError":
			return m.exception(name, m.stringify(a), "ExecutionFailure"), true
		case "Date":
			return m.webMakeDate(args, construct), true
		case "RegExp":
			return m.webRegExp(a, b, construct, "new RegExp(...)"), true
		}
		if !construct {
			m.fail("TypeError", "Constructor "+name+" requires 'new'.")
		}
		switch name {
		case "URL":
			return m.webURL(name, args), true
		case "Headers", "URLSearchParams":
			return m.webPairs(name, a), true

		}
	}
	switch name {
	case "array.directJoin":
		if a.K == "string" && (a.S == "" || !utf8.ValidString(a.S)) {
			x := m.arrayBuiltin("array.join", self, args)
			return str(jsstring.Normalize(x.S)), true
		}
	case "__defaultSort":
		if m.webStringSort(a) {
			return a, true
		}
	case "require", "import":
		if a.K == "string" {
			module := strings.TrimPrefix(a.S, "node:")
			exports := map[string]string{"url": "URL URLSearchParams", "buffer": "Buffer atob btoa", "util": "TextEncoder TextDecoder"}[module]
			if exports != "" {
				root := m.Heap[1]
				key := "\x00webModule:" + module
				mod := root.Props[key]
				if mod.R == 0 {
					mod = m.alloc("object")
					for _, name := range strings.Fields(exports) {
						m.Heap[mod.R].put(name, root.Props[name])
					}
					root.put(key, mod)
				}
				if name == "import" {
					p := m.alloc("promise")
					m.settle(p.R, mod, false)
					return p, true
				}
				return mod, true
			}
		}
	case "__stringIterator":
		if self.nullish() {
			m.webReceiverText("[Symbol.iterator]", self)
		}
		if self.K == "string" && !utf8.ValidString(self.S) {
			return m.newCollectionIterator(m.webStr("Symbol.iterator", self, nil), "values"), true
		}
	case "Number":
		if n, ok := m.webDateNumber(a); ok {
			return num(n), true
		}
	case "String.raw":
		return m.webRaw(args), true
	case "__webMatches":
		k := arg(args, 2).S
		if k == "replace" || k == "replaceAll" {
			m.webArg(k, 1, b)
			v := arg(args, 3)
			if m.restrictedCallback(v) && !(v.K == "host" && v.R != 0) {
				m.fail("TypeError", "String."+k+" cannot use this callable as a replacer; wrap it in an arrow function, e.g. (match) => fn(match).")
			}
			if v.K != "native" && v.K != "closure" && v.K != "bound" {
				m.webArg(k, 2, v)
			}
		}
		return m.webMatches(args), true
	case "__webReplace":
		return m.webReplace(a, b, arg(args, 2)), true
	case "__webSub":
		return str(m.webSub(a, b)), true
	case "__webCompare":
		m.webArg("localeCompare", 1, b)
		return m.webCompare(args), true
	case "__webCoerce":
		if a.K == "promise" {
			return str("[object Promise]"), true
		}
		return str(m.stringify(a)), true
	case "RegExp.escape":
		return str(webEscape(a.S)), true
	case "encodeURI", "encodeURIComponent", "decodeURI", "decodeURIComponent":
		if a.K == "object" {
			return str(m.webURI(name, a.text())), true
		}
		return str(m.webURI(name, m.stringify(a))), true
	case "URL.parse", "URL.canParse":
		return m.webURL(name, args), true
	case "structuredClone":
		if len(args) == 0 {
			m.fail("TypeError", "structuredClone requires 1 argument")
		}
		return m.webClone(a, map[int]value{}, 0), true
	case "crypto.randomUUID":
		var id [16]byte
		if m.Workflow != nil {
			m.fail("TypeError", "Use an external request for cryptographic randomness in workflows.")
		}
		rand.Read(id[:])
		id[6] = id[6]&15 | 64
		id[8] = id[8]&63 | 128
		return str(fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])), true
	}
	class, k, ok := strings.Cut(name, ".")
	if ok {
		switch class {
		case "Date":
			return m.webDate(k, self, args), true
		case "RegExp":
			return m.webExec(k, self, a), true
		case "URL", "URLSearchParams", "Headers":
			return m.webPairMethod(class, k, self, args), true
		}
	}
	return value{}, false
}
