package engine

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/dokedu/gongoscript/internal/jsstring"
)

func (m *machine) typedOption(options value, key string) value {
	if options.nullish() {
		return value{}
	}
	return m.boundaryRead(options, key)
}
func (m *machine) typedCodecNew(class string, label, options value) value {
	d := &typedData{}
	if class == "TextDecoder" {
		if label.K != "" {
			name := m.stringify(label)
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "utf-8", "utf8", "unicode-1-1-utf-8":
			default:
				m.fail("RangeError", fmt.Sprintf(`The %q encoding is not supported; only UTF-8 is.`, name))
			}
		}
		d.Fatal = m.typedOption(options, "fatal").truth()
		d.IgnoreBOM = m.typedOption(options, "ignoreBOM").truth()
	}
	return m.typedObject(class, d)
}
func (m *machine) typedCounts(read, written int) value {
	v := m.alloc("object")
	o := m.Heap[v.R]
	o.put("read", num(float64(read)))
	o.put("written", num(float64(written)))
	return v
}

func (m *machine) typedCodec(method string, self value, args []value) value {
	a, b := arg(args, 0), arg(args, 1)
	if method == "encode" || method == "encodeInto" {
		s := ""
		if a.K != "" || method == "encodeInto" {
			s = jsstring.WellFormed(m.stringify(a))
		}
		if method == "encode" {
			v := m.typedAlloc("Uint8Array", len(s))
			copy(m.typedBytes(v), s)
			return v
		}
		if !m.typedIsByte(b) {
			m.fail("TypeError", "TextEncoder.encodeInto expects a Uint8Array, received "+m.typedDescribe(b)+".")
		}
		data := m.typedBytes(b)
		read, written := 0, 0
		for _, r := range s {
			size := utf8.RuneLen(r)
			if written+size > len(data) {
				break
			}
			written += size
			read++
			if r > 0xffff {
				read++
			}
		}
		copy(data, s[:written])
		return m.typedCounts(read, written)
	}
	var src []byte
	if a.K != "" {
		if o := m.Heap[a.R]; o.Typed == nil || o.Typed.Buffer.R == 0 && o.Class != "ArrayBuffer" {
			m.fail("TypeError", "TextDecoder.decode expects an ArrayBuffer or a Uint8Array, received "+m.typedDescribe(a)+".")
		}
		src = m.typedBytes(a)
	}
	stream := m.typedOption(b, "stream").truth()
	d := m.Heap[self.R].Typed
	if len(d.Pending) > 0 {
		m.charge(len(src))
		src = append(d.Pending, src...)
		d.Pending = nil
	}
	return str(m.typedDecodeUTF8(src, d, stream))
}

// UTF-8 decoding consumes a maximal valid prefix on error (one replacement
// per invalid sequence), retaining an incomplete final sequence when streaming.
func (m *machine) typedDecodeUTF8(data []byte, d *typedData, stream bool) string {
	var s strings.Builder
	for len(data) > 0 {
		if stream && !utf8.FullRune(data) {
			d.Pending = append([]byte(nil), data...)
			break
		}
		r, n := utf8.DecodeRune(data)
		if r == utf8.RuneError && n == 1 {
			if d.Fatal {
				d.Started = false
				m.fail("TypeError", "TextDecoder.decode: the input is not valid utf-8.")
			}
			for n < len(data) && !utf8.FullRune(data[:n]) && data[n]&0xc0 == 0x80 {
				if n == 1 && (data[0] == 0xe0 && data[1] < 0xa0 || data[0] == 0xed && data[1] >= 0xa0 || data[0] == 0xf0 && data[1] < 0x90 || data[0] == 0xf4 && data[1] >= 0x90) {
					break
				}
				n++
			}
		}
		if r != '\ufeff' || d.IgnoreBOM || d.Started {
			m.charge(utf8.RuneLen(r))
			s.WriteRune(r)
		}
		d.Started = true
		data = data[n:]
	}
	if !stream {
		d.Started = false
	}
	return s.String()
}
func (m *machine) typedIsByte(v value) bool {
	o := m.Heap[v.R]
	return o.Typed != nil && (o.Class == "Uint8Array" || o.Class == "Buffer")
}
func typedLatin(data []byte, mask byte) string {
	var s strings.Builder
	for _, b := range data {
		s.WriteRune(rune(b & mask))
	}
	return s.String()
}
func (m *machine) typedBase64Global(name string, args []value) value {
	if len(args) == 0 {
		m.fail("TypeError", name+" requires 1 argument (a string)")
	}
	s := m.stringify(args[0])
	m.charge(len(s) * 3)
	const msg = "The string contains invalid characters."
	if name == "btoa" {
		data := make([]byte, 0, len(s))
		for _, r := range s {
			if r > 255 {
				m.fail("TypeError", msg)
			}
			data = append(data, byte(r))
		}
		return str(base64.StdEncoding.EncodeToString(data))
	}
	s = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == '\f' {
			return -1
		}
		return r
	}, s)
	enc := base64.StdEncoding
	if len(s)%4 != 0 {
		enc = base64.RawStdEncoding
	}
	data, err := enc.DecodeString(s)
	if err != nil {
		m.fail("TypeError", msg)
	}
	return str(typedLatin(data, 255))
}

func (m *machine) typedBase64Options(site string, opts value, encode bool) (*base64.Encoding, string) {
	if opts.K != "" && opts.K != "object" && opts.K != "array" && opts.K != "closure" && opts.K != "native" {
		m.fail("TypeError", site+" requires that options be an object.")
	}
	enc := base64.StdEncoding
	if x := m.typedOption(opts, "alphabet"); x.K != "" {
		switch x.S {
		case "base64":
		case "base64url":
			enc = base64.URLEncoding
		default:
			m.fail("TypeError", site+` requires that alphabet be "base64" or "base64url".`)
		}
	}
	handling := "loose"
	if encode {
		if m.typedOption(opts, "omitPadding").truth() {
			enc = enc.WithPadding(base64.NoPadding)
		}
	} else if x := m.typedOption(opts, "lastChunkHandling"); x.K != "" {
		switch x.S {
		case "loose", "stop-before-partial":
		case "strict":
			enc = enc.Strict()
		default:
			m.fail("TypeError", site+` requires that lastChunkHandling be "loose" or "strict" or "stop-before-partial".`)
		}
		handling = x.S
	}
	return enc, handling
}
func (m *machine) typedFormat(method string, self value, args []value) value {
	a, b := arg(args, 0), arg(args, 1)
	site := "Uint8Array.prototype." + method
	if strings.HasPrefix(method, "from") {
		site = "Uint8Array." + method
	} else if !m.typedIsByte(self) {
		m.typedIncompatible("Uint8Array", method, self)
	}
	switch method {
	case "toBase64":
		enc, _ := m.typedBase64Options(site, a, true)
		src := m.typedBytes(self)
		m.charge(enc.EncodedLen(len(src)))
		return str(enc.EncodeToString(src))
	case "toHex":
		src := m.typedBytes(self)
		m.charge(2 * len(src))
		return str(hex.EncodeToString(src))
	}
	if a.K != "string" {
		m.fail("TypeError", site+" expects a string.")
	}
	isHex := strings.HasSuffix(method, "Hex")
	var enc *base64.Encoding
	var mode string
	if !isHex {
		enc, mode = m.typedBase64Options(site, b, false)
	}
	setting := strings.HasPrefix(method, "set")
	var dst []byte
	if setting {
		dst = m.typedBytes(self)
	} else {
		n := len(a.S) / 2
		if !isHex {
			n = len(a.S)/4*3 + 3
		}
		n = min(n, typedLimit+3)
		m.charge(n)
		dst = make([]byte, n)
	}
	var read, written int
	if isHex {
		written = min(len(a.S)/2, len(dst))
		read = 2 * written
		if len(a.S)%2 != 0 {
			m.fail("SyntaxError", site+": the string is not valid hex.")
		}
		if _, err := hex.Decode(dst, []byte(a.S[:read])); err != nil {
			m.fail("SyntaxError", site+": the string is not valid hex.")
		}
	} else {
		var ok bool
		read, written, ok = typedBase64Decode(dst, a.S, enc, mode)
		if !ok {
			m.fail("SyntaxError", site+": the string is not valid base64.")
		}
	}
	if setting {
		return m.typedCounts(read, written)
	}
	return m.typedCopy("Uint8Array", dst[:written])
}

// Decode complete quanta only: setFromBase64 never splits a quantum to fill
// the last byte, and a later syntax error leaves preceding writes intact.
func typedBase64Decode(dst []byte, s string, enc *base64.Encoding, mode string) (int, int, bool) {
	var q [4]byte
	var chunk [3]byte
	n, read, written := 0, 0, 0
	ended := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case ' ', '\t', '\n', '\r', '\f':
			continue
		}
		if written == len(dst) {
			return read, written, true
		}
		if ended {
			return read, written, false
		}
		q[n] = c
		n++
		if n < 4 {
			continue
		}
		count, err := enc.Decode(chunk[:], q[:])
		if err != nil {
			return read, written, false
		}
		if count > len(dst)-written {
			return read, written, true
		}
		copy(dst[written:], chunk[:count])
		written += count
		read = i + 1
		n = 0
		ended = count != 3
	}
	if n > 0 {
		if mode == "strict" {
			return read, written, false
		}
		if mode == "stop-before-partial" {
			for i, c := range q[:n] {
				if c == '=' && i == 2 {
					continue
				}
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || enc == base64.StdEncoding && (c == '+' || c == '/') || enc == base64.URLEncoding && (c == '-' || c == '_')) {
					return read, written, false
				}
			}
			return read, written, true
		}
		count, err := enc.WithPadding(base64.NoPadding).Decode(chunk[:], q[:n])
		if err != nil {
			return read, written, false
		}
		if count > len(dst)-written {
			return read, written, true
		}
		copy(dst[written:], chunk[:count])
		written += count
	}
	return len(s), written, true
}
