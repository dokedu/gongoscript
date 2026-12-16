package engine

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

const webURLKeys = "href origin protocol username password host hostname port pathname search hash searchParams"
const webQuerySafe = "-_.!~*()$&+,/:;=?@%[]"

var webScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)

// RFC 3492 encoding of a single non-ASCII host label.
func webPunycode(label string) string {
	var b strings.Builder
	rs := []rune(label)
	for _, c := range rs {
		if c < 128 {
			b.WriteRune(c)
		}
	}
	basic := b.Len()
	if basic == len(rs) {
		return label
	}
	if basic != 0 {
		b.WriteByte('-')
	}
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	n, delta, bias := 128, 0, 72
	for done := basic; done < len(rs); n++ {
		next := 0x110000
		for _, c := range rs {
			if int(c) >= n {
				next = min(next, int(c))
			}
		}
		delta += (next - n) * (done + 1)
		n = next
		for _, c := range rs {
			if int(c) < n {
				delta++
			}
			if int(c) != n {
				continue
			}
			q := delta
			for k := 36; ; k += 36 {
				t := min(26, max(1, k-bias))
				if q < t {
					break
				}
				b.WriteByte(alphabet[t+(q-t)%(36-t)])
				q = (q - t) / (36 - t)
			}
			b.WriteByte(alphabet[q])
			d := delta / 2
			if done == basic {
				d = delta / 700
			}
			d += d / (done + 1)
			bias = 0
			for d > 455 {
				d /= 35
				bias += 36
			}
			bias += 36 * d / (d + 38)
			delta = 0
			done++
		}
		delta++
	}
	return "xn--" + b.String()
}
func webHost(host, port, scheme string) string {
	if strings.Contains(host, ":") {
		host = "[" + strings.Trim(host, "[]") + "]"
	}
	if port == "" || port == "80" && (scheme == "http" || scheme == "ws") || port == "443" && (scheme == "https" || scheme == "wss") || port == "21" && scheme == "ftp" {
		return host
	}
	return host + ":" + port
}
func webParseURL(raw, base string, withBase bool) *url.URL {
	u, err := url.Parse(strings.TrimSpace(jsstring.WellFormed(raw)))
	if err != nil {
		return nil
	}
	if withBase {
		b := webParseURL(base, "", false)
		if b == nil {
			return nil
		}
		u = b.ResolveReference(u)
	}
	if u.Scheme == "" {
		return nil
	}
	if webIn(u.Scheme, "https http ws wss ftp") && u.Hostname() == "" {
		return nil
	}
	if port := u.Port(); port != "" {
		if _, e := strconv.ParseUint(port, 10, 16); e != nil {
			return nil
		}
	}
	if u.Host != "" {
		labels := strings.Split(strings.ToLower(u.Hostname()), ".")
		for i, label := range labels {
			if len(label) > 256 {
				return nil
			}
			labels[i] = webPunycode(label)
		}
		u.Host = webHost(strings.Join(labels, "."), u.Port(), u.Scheme)
		if u.Path == "" {
			u.Path = "/"
		}
		u = u.ResolveReference(&url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery, Fragment: u.Fragment, ForceQuery: u.ForceQuery})
	}
	u.RawQuery = webPercent(u.RawQuery, webQuerySafe, false)
	return u
}
func (m *machine) webURL(name string, args []value) value {
	a, b := arg(args, 0), arg(args, 1)
	if name == "URL" && len(args) == 0 {
		m.fail("TypeError", "new URL(...) requires a URL string and an optional base URL.")
	}
	u := webParseURL(m.stringify(a), m.stringify(b), b.K != "")
	if name == "URL.canParse" {
		return boolean(u != nil)
	}
	if u == nil {
		if name == "URL.parse" {
			return value{K: "null"}
		}
		if b.K != "" {
			m.fail("TypeError", "new URL(...) received an invalid URL or base URL.")
		}
		m.fail("TypeError", "new URL(...) received an invalid URL.")
	}
	v := m.webNew("URL")
	w := m.Heap[v.R].Web
	w.Href = u.String()
	m.charge(4 * len(w.Href))
	return v
}
func (m *machine) webURLProp(w *webData, k string) value {
	u, e := url.Parse(w.Href)
	if e != nil {
		return str("")
	}
	switch k {
	case "href":
		return str(w.Href)
	case "origin":
		if u.Scheme == "blob" {
			u = webParseURL(u.Opaque, "", false)
		}
		if u != nil && webIn(u.Scheme, "https http ftp ws wss") {
			return str(u.Scheme + "://" + u.Host)
		}
		return str("null")
	case "protocol":
		return str(u.Scheme + ":")
	case "host":
		return str(u.Host)
	case "hostname":
		return str(webHost(u.Hostname(), "", ""))
	case "port":
		return str(u.Port())
	case "pathname":
		if u.Opaque != "" {
			return str(u.Opaque)
		}
		return str(u.EscapedPath())
	case "username":
		return str(u.User.Username())
	case "password":
		p, _ := u.User.Password()
		return str(p)
	case "search":
		if u.RawQuery != "" {
			return str("?" + u.RawQuery)
		}
	case "hash":
		if u.Fragment != "" {
			return str("#" + u.EscapedFragment())
		}
	case "searchParams":
		if w.Related.R == 0 {
			p := m.webPairs("URLSearchParams", str(u.RawQuery))
			w.Related = p
		}
		return w.Related
	}
	return str("")
}
func (m *machine) webURLSet(w *webData, k, s string) {
	u, e := url.Parse(w.Href)
	if e != nil {
		return
	}
	s = jsstring.WellFormed(s)
	switch k {
	case "href":
		u = webParseURL(s, "", false)
		if u == nil {
			m.fail("TypeError", "URL.href received an invalid value.")
		}
	case "protocol":
		scheme := strings.TrimSuffix(strings.ToLower(s), ":")
		if !webScheme.MatchString(scheme) {
			return
		}
		u.Scheme = scheme
		u.Host = webHost(u.Hostname(), u.Port(), scheme)
	case "port":
		if s != "" {
			if _, e := strconv.ParseUint(s, 10, 16); e != nil {
				return
			}
		}
		u.Host = webHost(u.Hostname(), s, u.Scheme)
	case "host", "hostname":
		h := webParseURL(u.Scheme+"://"+s, "", false)
		if h == nil {
			return
		}
		port := u.Port()
		if k == "host" && h.Port() != "" {
			port = h.Port()
		}
		u.Host = webHost(h.Hostname(), port, u.Scheme)
	case "username":
		if pw, ok := u.User.Password(); ok {
			u.User = url.UserPassword(s, pw)
		} else {
			u.User = url.User(s)
		}
	case "password":
		u.User = url.UserPassword(u.User.Username(), s)
	case "pathname":
		if !strings.HasPrefix(s, "/") {
			s = "/" + s
		}
		u.RawPath = s
		u.Path = s
		if decoded, err := url.PathUnescape(s); err == nil {
			u.Path = decoded
		}
	case "search":
		u.RawQuery = webPercent(strings.TrimPrefix(s, "?"), webQuerySafe, false)
		u.ForceQuery = s == "?"
	case "hash":
		u.Fragment = strings.TrimPrefix(s, "#")
		u.RawFragment = ""
	}
	w.Href = u.String()
	m.charge(len(w.Href))
	if w.Related.R != 0 && (k == "search" || k == "href") {
		m.Heap[w.Related.R].Web.Pairs = webParseQuery(u.RawQuery)
	}
}

func webQuery(pairs [][2]string) string {
	var b strings.Builder
	for i, p := range pairs {
		if i != 0 {
			b.WriteByte('&')
		}
		b.WriteString(webPercent(p[0], "-_.*", true))
		b.WriteByte('=')
		b.WriteString(webPercent(p[1], "-_.*", true))
	}
	return b.String()
}
func webParseQuery(s string) [][2]string {
	var pairs [][2]string
	decode := func(x string) string {
		y, e := url.QueryUnescape(x)
		if e != nil {
			return strings.ReplaceAll(x, "+", " ")
		}
		return strings.ToValidUTF8(y, "�")
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(s, "?"), "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		pairs = append(pairs, [2]string{decode(k), decode(v)})
	}
	return pairs
}

func (m *machine) webPairText(v value) string {
	if v.K == "object" {
		if fn := m.boundaryRead(v, "toString"); fn.K == "closure" {
			return m.stringify(m.boundaryCall(fn, v))
		}
	}
	return m.stringify(v)
}

func (m *machine) webPairs(class string, input value) value {
	v := m.webNew(class)
	w := m.Heap[v.R].Web
	if input.K == "symbol" && class == "URLSearchParams" {
		m.fail("TypeError", "new URLSearchParams(...) expects a query string, data object, iterable pairs, or URLSearchParams.")
	}
	if input.K == "" {
		return v
	}
	if class == "URLSearchParams" && input.K != "object" && input.K != "array" && input.K != "native" && input.K != "closure" && input.K != "host" && input.K != "namespace" {
		s := jsstring.WellFormed(m.stringify(input))
		m.charge(len(s) * 32)
		w.Pairs = webParseQuery(s)
		return v
	}
	if input.K != "array" && input.K != "object" {
		if class == "Headers" {
			m.fail("TypeError", "new Headers(...) expects a record of names to values, iterable [name, value] pairs, or Headers.")
		}
		m.fail("TypeError", "new URLSearchParams(...) expects a query string, data object, or synchronous iterable pairs.")
	}
	add := func(key, x value) { m.webPairMethod(class, "append", v, []value{key, x}) }
	if input.K == "array" || m.get(input, "Symbol.iterator").K != "" {
		items := input
		if input.K != "array" {
			items = m.boundaryCall(m.Heap[1].Props["__collect"], value{}, input)
		}
		for _, item := range m.Heap[items.R].Items {
			if item.K != "array" || len(m.Heap[item.R].Items) != 2 {
				m.fail("TypeError", "new "+class+"(...) expects iterable [name, value] pairs.")
			}
			pair := m.Heap[item.R].Items
			add(pair[0], pair[1])
		}
	} else {
		for _, key := range m.keys(input) {
			add(str(key), m.boundaryRead(input, key))
		}
	}
	return v
}

var webHeaderToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9a-zA-Z-]+$")

func (m *machine) webPairMethod(class, k string, self value, args []value) value {
	required := 1
	if webIn(k, "sort toJSON toString entries Symbol.iterator keys values getSetCookie") {
		required = 0
	} else if k == "append" || k == "set" {
		required = 2
	}
	if len(args) < required {
		suffix := ""
		if required > 1 {
			suffix = "s"
		}
		m.fail("TypeError", fmt.Sprintf("%s.%s requires %d argument%s.", class, k, required, suffix))
	}
	if m.webClass(self) != class {
		m.webReceiver(class, k, self)
	}
	w := m.Heap[self.R].Web
	if k == "toString" || k == "toJSON" {
		return str(m.stringify(self))
	}
	headers := class == "Headers"
	if webIn(k, "entries Symbol.iterator keys values getSetCookie") {
		var out []value
		for _, p := range w.Pairs {
			switch k {
			case "keys":
				out = append(out, str(p[0]))
			case "values":
				out = append(out, str(p[1]))
			case "getSetCookie":
				if p[0] == "set-cookie" {
					out = append(out, str(p[1]))
				}
			default:
				out = append(out, m.array([]value{str(p[0]), str(p[1])}))
			}
		}
		a := m.array(out)
		if k == "getSetCookie" {
			return a
		}
		return m.newCollectionIterator(a, "values")
	}
	name, text := "", ""
	if required > 0 {
		name = m.webPairText(args[0])
	}
	optional := !headers && (k == "delete" || k == "has") && arg(args, 1).K != ""
	if required == 2 || optional {
		text = m.webPairText(args[1])
	}
	if headers {
		if !webHeaderToken.MatchString(name) {
			m.fail("TypeError", "Invalid header name: '"+name+"'")
		}
		name = strings.ToLower(name)
		text = strings.Trim(text, " \t\r\n")
		if strings.ContainsAny(text, "\x00\r\n") || !utf8.ValidString(text) || strings.IndexFunc(text, func(r rune) bool { return r > 255 }) >= 0 {
			m.fail("TypeError", "Header '"+name+"' has invalid value")
		}
	} else {
		name = jsstring.WellFormed(name)
		text = jsstring.WellFormed(text)
	}
	var values []value
	first := -1
	for i, p := range w.Pairs {
		if p[0] == name && (!optional || text == p[1]) {
			if first < 0 {
				first = i
			}
			values = append(values, str(p[1]))
		}
	}
	switch k {
	case "get":
		if first < 0 {
			return value{K: "null"}
		}
		if headers && len(values) > 1 {
			var all []string
			for _, v := range values {
				all = append(all, v.S)
			}
			return str(strings.Join(all, ", "))
		}
		return values[0]
	case "getAll":
		return m.array(values)
	case "has":
		return boolean(first >= 0)
	case "sort":
		slices.SortStableFunc(w.Pairs, func(a, b [2]string) int { return slices.Compare(jsstring.Encode(a[0]), jsstring.Encode(b[0])) })
	case "delete":
		w.Pairs = slices.DeleteFunc(w.Pairs, func(p [2]string) bool { return p[0] == name && (!optional || p[1] == text) })
	case "append", "set":
		m.charge(len(name) + len(text) + 48)
		if first < 0 || k == "append" && (!headers || name == "set-cookie") {
			w.Pairs = append(w.Pairs, [2]string{name, text})
		} else if k == "append" {
			m.charge(len(w.Pairs[first][1]))
			w.Pairs[first][1] += ", " + text
		} else {
			w.Pairs[first][1] = text
			w.Pairs = append(w.Pairs[:first+1], slices.DeleteFunc(w.Pairs[first+1:], func(p [2]string) bool { return p[0] == name })...)
		}
		if headers {
			slices.SortStableFunc(w.Pairs, func(a, b [2]string) int {
				if a[0] == "set-cookie" && b[0] != "set-cookie" {
					return 1
				}
				if b[0] == "set-cookie" && a[0] != "set-cookie" {
					return -1
				}
				return strings.Compare(a[0], b[0])
			})
		}
	}
	if w.Related.R != 0 {
		parent := m.Heap[w.Related.R].Web
		if u, err := url.Parse(parent.Href); err == nil {
			u.RawQuery = webQuery(w.Pairs)
			u.ForceQuery = false
			parent.Href = u.String()
			m.charge(len(parent.Href))
		}
	}
	return value{}
}
