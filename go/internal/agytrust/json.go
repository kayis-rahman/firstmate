package agytrust

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The store is rewritten the way Node's JSON.parse then
// JSON.stringify(value, null, 2) would, so every unrelated key, its order,
// and its number and string spelling come back out as the script left them.

type kind int

const (
	kNull kind = iota
	kBool
	kNum
	kStr
	kArr
	kObj
)

type jv struct {
	k    kind
	b    bool
	n    float64
	s    string
	arr  []*jv
	keys []string
	m    map[string]*jv
}

func newObj() *jv { return &jv{k: kObj, m: map[string]*jv{}} }

func (o *jv) get(key string) *jv { return o.m[key] }

// set keeps a repeated key at its first position with the last value, as
// JSON.parse does.
func (o *jv) set(key string, v *jv) {
	if _, ok := o.m[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.m[key] = v
}

// jsDecode is Buffer.toString("utf8"): each maximal invalid subpart becomes one
// U+FFFD.
func jsDecode(b []byte) string {
	var sb strings.Builder
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r != utf8.RuneError || size != 1 {
			sb.Write(b[i : i+size])
			i += size
			continue
		}
		need, lo, hi := 0, byte(0x80), byte(0xBF)
		switch c := b[i]; {
		case c >= 0xC2 && c <= 0xDF:
			need = 1
		case c >= 0xE0 && c <= 0xEF:
			need = 2
			if c == 0xE0 {
				lo = 0xA0
			} else if c == 0xED {
				hi = 0x9F
			}
		case c >= 0xF0 && c <= 0xF4:
			need = 3
			if c == 0xF0 {
				lo = 0x90
			} else if c == 0xF4 {
				hi = 0x8F
			}
		}
		j := i + 1
		for k := 0; k < need && j < len(b) && b[j] >= lo && b[j] <= hi; k++ {
			j++
			lo, hi = 0x80, 0xBF
		}
		sb.WriteString("�")
		i = j
	}
	return sb.String()
}

// jsString is how Node reads an argv string: invalid UTF-8 becomes U+FFFD.
func jsString(s string) string { return jsDecode([]byte(s)) }

// isJSSpace is ECMAScript WhiteSpace plus LineTerminator, what trim() removes.
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

type parser struct {
	s string
	i int
}

func parseJSON(s string) (*jv, error) {
	p := &parser{s: s}
	p.ws()
	v, err := p.value()
	if err != nil {
		return nil, err
	}
	p.ws()
	if p.i < len(p.s) {
		return nil, p.unexpected()
	}
	return v, nil
}

func (p *parser) unexpected() error {
	if p.i >= len(p.s) {
		return fmt.Errorf("Unexpected end of JSON input")
	}
	r, _ := utf8.DecodeRuneInString(p.s[p.i:])
	return fmt.Errorf("Unexpected token '%c', \"%s\" is not valid JSON", r, p.s)
}

func (p *parser) ws() {
	for p.i < len(p.s) && strings.IndexByte(" \t\n\r", p.s[p.i]) >= 0 {
		p.i++
	}
}

func (p *parser) value() (*jv, error) {
	if p.i >= len(p.s) {
		return nil, p.unexpected()
	}
	switch c := p.s[p.i]; {
	case c == '{':
		return p.object()
	case c == '[':
		return p.array()
	case c == '"':
		s, err := p.str()
		if err != nil {
			return nil, err
		}
		return &jv{k: kStr, s: s}, nil
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	}
	for lit, v := range map[string]*jv{"true": {k: kBool, b: true}, "false": {k: kBool}, "null": {k: kNull}} {
		if strings.HasPrefix(p.s[p.i:], lit) {
			p.i += len(lit)
			return v, nil
		}
	}
	return nil, p.unexpected()
}

func (p *parser) object() (*jv, error) {
	o := newObj()
	p.i++
	p.ws()
	if p.i < len(p.s) && p.s[p.i] == '}' {
		p.i++
		return o, nil
	}
	for {
		p.ws()
		if p.i >= len(p.s) || p.s[p.i] != '"' {
			return nil, p.unexpected()
		}
		key, err := p.str()
		if err != nil {
			return nil, err
		}
		p.ws()
		if p.i >= len(p.s) || p.s[p.i] != ':' {
			return nil, p.unexpected()
		}
		p.i++
		p.ws()
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		o.set(key, v)
		p.ws()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
			continue
		}
		if p.i < len(p.s) && p.s[p.i] == '}' {
			p.i++
			return o, nil
		}
		return nil, p.unexpected()
	}
}

func (p *parser) array() (*jv, error) {
	a := &jv{k: kArr}
	p.i++
	p.ws()
	if p.i < len(p.s) && p.s[p.i] == ']' {
		p.i++
		return a, nil
	}
	for {
		p.ws()
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		a.arr = append(a.arr, v)
		p.ws()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
			continue
		}
		if p.i < len(p.s) && p.s[p.i] == ']' {
			p.i++
			return a, nil
		}
		return nil, p.unexpected()
	}
}

func (p *parser) number() (*jv, error) {
	start := p.i
	digits := func() int {
		n := 0
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
			n++
		}
		return n
	}
	if p.s[p.i] == '-' {
		p.i++
	}
	if p.i < len(p.s) && p.s[p.i] == '0' {
		p.i++
	} else if digits() == 0 {
		return nil, p.unexpected()
	}
	if p.i < len(p.s) && p.s[p.i] == '.' {
		p.i++
		if digits() == 0 {
			return nil, p.unexpected()
		}
	}
	if p.i < len(p.s) && (p.s[p.i] == 'e' || p.s[p.i] == 'E') {
		p.i++
		if p.i < len(p.s) && (p.s[p.i] == '+' || p.s[p.i] == '-') {
			p.i++
		}
		if digits() == 0 {
			return nil, p.unexpected()
		}
	}
	f, _ := strconv.ParseFloat(p.s[start:p.i], 64)
	return &jv{k: kNum, n: f}, nil
}

// str reads a string literal. A lone surrogate escape is kept as its WTF-8
// bytes so stringify can write it back as an escape.
func (p *parser) str() (string, error) {
	p.i++
	var sb strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == '"':
			p.i++
			return sb.String(), nil
		case c < 0x20:
			return "", p.unexpected()
		case c != '\\':
			sb.WriteByte(c)
			p.i++
		default:
			p.i++
			if p.i >= len(p.s) {
				return "", p.unexpected()
			}
			e := p.s[p.i]
			p.i++
			if esc := strings.IndexByte("\"\\/bfnrt", e); esc >= 0 {
				sb.WriteByte("\"\\/\b\f\n\r\t"[esc])
				continue
			}
			if e != 'u' {
				p.i--
				return "", p.unexpected()
			}
			u, ok := p.hex4()
			if !ok {
				return "", p.unexpected()
			}
			if u >= 0xD800 && u < 0xDC00 && strings.HasPrefix(p.s[p.i:], "\\u") {
				save := p.i
				p.i += 2
				if lo, ok := p.hex4(); ok && lo >= 0xDC00 && lo < 0xE000 {
					sb.WriteRune(rune(0x10000 + (u-0xD800)<<10 + (lo - 0xDC00)))
					continue
				}
				p.i = save
			}
			if u >= 0xD800 && u < 0xE000 {
				sb.Write([]byte{0xED, byte(0x80 | u>>6&0x3F), byte(0x80 | u&0x3F)})
			} else {
				sb.WriteRune(rune(u))
			}
		}
	}
	return "", p.unexpected()
}

func (p *parser) hex4() (int, bool) {
	if p.i+4 > len(p.s) {
		return 0, false
	}
	n, err := strconv.ParseUint(p.s[p.i:p.i+4], 16, 16)
	if err != nil || strings.ContainsAny(p.s[p.i:p.i+4], "+-_") {
		return 0, false
	}
	p.i += 4
	return int(n), true
}

// stringify is JSON.stringify(v, null, 2).
func stringify(v *jv, indent string) string {
	switch v.k {
	case kNull:
		return "null"
	case kBool:
		return strconv.FormatBool(v.b)
	case kNum:
		return jsNumber(v.n)
	case kStr:
		return quote(v.s)
	case kArr:
		if len(v.arr) == 0 {
			return "[]"
		}
		inner := indent + "  "
		parts := make([]string, len(v.arr))
		for i, e := range v.arr {
			parts[i] = inner + stringify(e, inner)
		}
		return "[\n" + strings.Join(parts, ",\n") + "\n" + indent + "]"
	}
	if len(v.keys) == 0 {
		return "{}"
	}
	inner := indent + "  "
	var parts []string
	for _, k := range orderedKeys(v.keys) {
		parts = append(parts, inner+quote(k)+": "+stringify(v.m[k], inner))
	}
	return "{\n" + strings.Join(parts, ",\n") + "\n" + indent + "}"
}

// orderedKeys lists array-index keys first in ascending order, then the rest
// in insertion order, which is how a JS object enumerates.
func orderedKeys(keys []string) []string {
	var idx, rest []string
	for _, k := range keys {
		if isArrayIndex(k) {
			idx = append(idx, k)
		} else {
			rest = append(rest, k)
		}
	}
	for i := 1; i < len(idx); i++ {
		for j := i; j > 0 && lessIndex(idx[j], idx[j-1]); j-- {
			idx[j], idx[j-1] = idx[j-1], idx[j]
		}
	}
	return append(idx, rest...)
}

func lessIndex(a, b string) bool {
	x, _ := strconv.ParseUint(a, 10, 64)
	y, _ := strconv.ParseUint(b, 10, 64)
	return x < y
}

func isArrayIndex(k string) bool {
	if k == "0" {
		return true
	}
	if k == "" || k[0] < '1' || k[0] > '9' || len(k) > 10 {
		return false
	}
	n, err := strconv.ParseUint(k, 10, 64)
	return err == nil && n <= 4294967294
}

func quote(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"':
			sb.WriteString("\\\"")
		case c == '\\':
			sb.WriteString("\\\\")
		case c == '\b':
			sb.WriteString("\\b")
		case c == '\f':
			sb.WriteString("\\f")
		case c == '\n':
			sb.WriteString("\\n")
		case c == '\r':
			sb.WriteString("\\r")
		case c == '\t':
			sb.WriteString("\\t")
		case c < 0x20:
			fmt.Fprintf(&sb, "\\u%04x", c)
		case c == 0xED && i+2 < len(s) && s[i+1] >= 0xA0 && s[i+1] <= 0xBF:
			fmt.Fprintf(&sb, "\\u%04x", 0xD000|int(s[i+1]&0x3F)<<6|int(s[i+2]&0x3F))
			i += 3
			continue
		default:
			sb.WriteByte(c)
		}
		i++
	}
	sb.WriteByte('"')
	return sb.String()
}

// jsNumber is Number.prototype.toString for a finite double; JSON.stringify
// writes null for anything else.
func jsNumber(f float64) string {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return "null"
	}
	if f == 0 {
		return "0"
	}
	sign := ""
	if f < 0 {
		sign, f = "-", -f
	}
	e := strconv.FormatFloat(f, 'e', -1, 64)
	mant, expStr, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(expStr)
	k, n := len(digits), exp+1
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits
	}
	x := n - 1
	es := "+"
	if x < 0 {
		es, x = "-", -x
	}
	if k == 1 {
		return fmt.Sprintf("%s%se%s%d", sign, digits, es, x)
	}
	return fmt.Sprintf("%s%s.%se%s%d", sign, digits[:1], digits[1:], es, x)
}
