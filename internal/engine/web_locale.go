package engine

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

// The standard library exposes case and category data but not normalization.
// Map common Latin and Greek decompositions; Hangul is algorithmic.
var webDecomp = map[rune][]rune{}
var webCompose = map[[2]rune]rune{}

func init() {
	for mark, pairs := range map[rune]string{
		'\u0300': "AÀEÈIÌOÒUÙYỲ",
		'\u0301': "AÁCĆEÉGǴIÍKḰLĹMḾNŃOÓPṔRŔSŚUÚWẂYÝZŹΑΆΕΈΗΉΙΊΟΌΥΎΩΏ",
		'\u0302': "AÂCĈEÊGĜHĤIÎJĴOÔSŜUÛWŴYŶZẐ",
		'\u0303': "AÃEẼIĨNÑOÕUŨYỸ",
		'\u0304': "AĀEĒIĪOŌUŪYȲ",
		'\u0306': "AĂEĔGĞIĬOŎUŬ",
		'\u0307': "BḂCĊDḊEĖFḞGĠHḢMṀNṄPṖRṘSṠTṪWẆXẊYẎZŻ",
		'\u0308': "AÄEËHḦIÏOÖUÜWẄXẌYŸΙΪΥΫ",
		'\u030a': "AÅUŮ",
		'\u030b': "OŐUŰ",
		'\u030c': "AǍCČDĎEĚGǦHȞIǏKǨLĽNŇOǑRŘSŠTŤUǓZŽ",
		'\u0327': "CÇDḐEȨGĢHḨKĶLĻNŅRŖSŞTŢ",
		'\u0328': "AĄEĘIĮOǪUŲ",
	} {
		r := []rune(pairs + strings.ToLower(pairs))
		for i := 0; i < len(r); i += 2 {
			webDecomp[r[i+1]] = []rune{r[i], mark}
			webCompose[[2]rune{r[i], mark}] = r[i+1]
		}
	}
	webDecomp['İ'] = []rune{'I', 0x307}
	webCompose[[2]rune{'I', 0x307}] = 'İ'
	webDecomp['Å'] = webDecomp['Å']
}

var webCompat = strings.NewReplacer("ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi", "ﬄ", "ffl", "ﬅ", "st", "ﬆ", "st", "\u00a0", " ", "²", "2", "³", "3", "¹", "1")

func webNormalize(s, form string) string {
	compat := strings.Contains(form, "K")
	if compat {
		s = webCompat.Replace(s)
	}
	var out []rune
	for _, r := range webRunes(s, true) {
		if compat && r >= 0xff01 && r <= 0xff5e {
			r -= 0xfee0
		}
		if a := webDecomp[r]; a != nil {
			out = append(out, a...)
		} else if r >= 0xac00 && r < 0xd7a4 {
			n := r - 0xac00
			out = append(out, 0x1100+n/588, 0x1161+n%588/28)
			if n%28 != 0 {
				out = append(out, 0x11a7+n%28)
			}
		} else {
			out = append(out, r)
		}
	}
	if strings.HasSuffix(form, "C") {
		dst := out[:0]
		for _, r := range out {
			if i := len(dst) - 1; i >= 0 {
				a := dst[i]
				if c := webCompose[[2]rune{a, r}]; c != 0 {
					dst[i] = c
					continue
				}
				if a >= 0x1100 && a < 0x1113 && r >= 0x1161 && r < 0x1176 {
					dst[i] = 0xac00 + (a-0x1100)*588 + (r-0x1161)*28
					continue
				}
				if a >= 0xac00 && a < 0xd7a4 && (a-0xac00)%28 == 0 && r > 0x11a7 && r < 0x11c3 {
					dst[i] += r - 0x11a7
					continue
				}
			}
			dst = append(dst, r)
		}
		out = dst
	}
	return webFromRunes(out)
}

type webCollator struct {
	locale, sensitivity         string
	upper, numeric, ignorePunct bool
}

func (c webCollator) key(s string) [3][]int {
	var key [3][]int
	if strings.HasPrefix(c.locale, "sv") {
		s = strings.NewReplacer("å", "{", "ä", "|", "ö", "}", "Å", "{", "Ä", "|", "Ö", "}").Replace(s)
	}
	if strings.Contains(c.locale, "-co-trad") {
		s = strings.ReplaceAll(s, "ch", "c{")
	}
	rs := webRunes(webNormalize(s, "NFD"), true)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r) {
			continue
		}
		if c.ignorePunct && (unicode.IsPunct(r) || unicode.IsSpace(r)) {
			continue
		}
		if unicode.Is(unicode.Mn, r) {
			key[1] = append(key[1], int(r))
			continue
		}
		if c.numeric && '0' <= r && r <= '9' {
			j := i + 1
			for j < len(rs) && rs[j] >= '0' && rs[j] <= '9' {
				j++
			}
			for i < j-1 && rs[i] == '0' {
				i++
			}
			key[0] = append(key[0], 1000, j-i)
			for ; i < j; i++ {
				key[0] = append(key[0], int(rs[i]))
			}
			i--
			continue
		}
		p := unicode.ToLower(r)
		weight := int(p)*2 + 2000
		switch {
		case p == ' ':
			weight = 1
		case p == '_':
			weight = 2
		case p == '-':
			weight = 3
		case p == 'ı':
			weight = 2000 + 'i'*2 + 1
		case p == 'ß':
			weight = 2000 + 's'*2
			key[0] = append(key[0], weight)
			key[1] = append(key[1], 1)
		case p == 0xfffd || p == 0xffff:
			weight = 0x500000 + int(p)
		case utf16.IsSurrogate(p) || unicode.Is(unicode.Co, p) || !unicode.IsGraphic(p) && p >= 0x80:
			weight = 0x300000 + int(p)
		case unicode.Is(unicode.Lm, p) && unicode.Is(unicode.Hiragana, p):
			weight = 30
		case unicode.IsSymbol(p) && p != '|':
			weight = 20
			key[1] = append(key[1], int(p))
		case unicode.IsPunct(p) && p != '{' && p != '}':
			weight = 10
			key[1] = append(key[1], int(p))
		}
		key[0] = append(key[0], weight)
		key[1] = append(key[1], 0)
		if unicode.IsUpper(r) != c.upper {
			key[2] = append(key[2], 1)
		} else {
			key[2] = append(key[2], 0)
		}
	}
	return key
}

var webLanguage = regexp.MustCompile(`^[a-zA-Z]{2,8}(-[a-zA-Z0-9]{1,8})*$`)
var webCollation = regexp.MustCompile(`^[a-zA-Z0-9]{3,8}(-[a-zA-Z0-9]{3,8})*$`)

func (m *machine) webLanguageTag(v value) string {
	tags := []value{v}
	if v.K == "array" {
		tags = m.Heap[v.R].Items
	} else if v.K != "string" {
		return ""
	}
	tag := ""
	for _, x := range tags {
		if x.K == "object" {
			x = str(m.stringify(x))
		}
		if x.K != "string" {
			m.fail("TypeError", "String.localeCompare: locale value must be a string or object")
		}
		if !webLanguage.MatchString(x.S) {
			m.fail("RangeError", "String.localeCompare: invalid language tag: "+x.S)
		}
		if tag == "" {
			tag = strings.ToLower(x.S)
		}
	}
	return tag
}
func (m *machine) webCompare(args []value) value {
	a, b := m.webReceiverText("localeCompare", arg(args, 0)), m.stringify(arg(args, 1))
	loc, opt := arg(args, 2), arg(args, 3)
	if loc.K == "null" || opt.K == "null" {
		m.fail("TypeError", "String.localeCompare cannot take null locales or options; pass undefined for the defaults.")
	}
	c := webCollator{locale: m.webLanguageTag(loc)}
	c.upper = strings.Contains(c.locale, "-kf-upper")
	c.numeric = strings.Contains(c.locale, "-kn") && !strings.Contains(c.locale, "-kn-false")
	if opt.R != 0 {
		options := m.Heap[opt.R].Props
		for _, rule := range []struct {
			name    string
			choices []string
		}{
			{"usage", []string{"sort", "search"}}, {"localeMatcher", []string{"lookup", "best fit"}}, {"caseFirst", []string{"upper", "lower", "false"}}, {"sensitivity", []string{"base", "accent", "case", "variant"}},
		} {
			v := options[rule.name]
			if v.K == "" || slices.Contains(rule.choices, v.text()) {
				continue
			}
			names := make([]string, len(rule.choices))
			for i, s := range rule.choices {
				names[i] = strconv.Quote(s)
			}
			sep := " or "
			if len(names) > 2 {
				sep = ", or "
			}
			m.fail("RangeError", "String.localeCompare: "+rule.name+" must be either "+strings.Join(names[:len(names)-1], ", ")+sep+names[len(names)-1])
		}
		if v := options["collation"]; v.K != "" && !webCollation.MatchString(v.text()) {
			m.fail("RangeError", "String.localeCompare: collation is not a well-formed collation value")
		}
		c.sensitivity = options["sensitivity"].S
		if v := options["caseFirst"]; v.K != "" {
			c.upper = v.S == "upper"
		}
		if v := options["numeric"]; v.K != "" {
			c.numeric = v.truth()
		}
		c.ignorePunct = options["ignorePunctuation"].truth()
	}
	m.charge(96 * (len(a) + len(b)))
	x, y := c.key(a), c.key(b)
	for i := range x {
		if i == 1 && webIn(c.sensitivity, "case base") || i == 2 && webIn(c.sensitivity, "accent base") {
			continue
		}
		if n := slices.Compare(x[i], y[i]); n != 0 {
			return num(float64(n))
		}
	}
	return num(0)
}
