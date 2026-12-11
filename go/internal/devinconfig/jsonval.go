package devinconfig

// An order-preserving JSON value model that reproduces jq 1.7's output: object
// keys keep insertion order, number literals keep their decNumber canonical
// text, and strings are escaped the way jq escapes them.

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

type kind int

const (
	kNull kind = iota
	kFalse
	kTrue
	kNumber
	kString
	kArray
	kObject
)

type value struct {
	k    kind
	s    string // number text or string content
	arr  []*value
	keys []string
	obj  map[string]*value
}

func newObject() *value { return &value{k: kObject, obj: map[string]*value{}} }

func str(s string) *value { return &value{k: kString, s: s} }
func num(s string) *value { return &value{k: kNumber, s: s} }
func boolean(b bool) *value {
	if b {
		return &value{k: kTrue}
	}
	return &value{k: kFalse}
}

// set stores key in place when present, else appends it.
func (v *value) set(key string, x *value) {
	if _, ok := v.obj[key]; !ok {
		v.keys = append(v.keys, key)
	}
	v.obj[key] = x
}

func (v *value) get(key string) *value {
	if x, ok := v.obj[key]; ok {
		return x
	}
	return &value{k: kNull}
}

// falsy is jq's test for the left side of the // operator.
func (v *value) falsy() bool { return v.k == kNull || v.k == kFalse }

func typeName(v *value) string {
	switch v.k {
	case kNull:
		return "null"
	case kFalse, kTrue:
		return "boolean"
	case kNumber:
		return "number"
	case kString:
		return "string"
	case kArray:
		return "array"
	}
	return "object"
}

type parser struct {
	b []byte
	i int
}

// perr is a parse error and the number of input bytes jq had consumed when it
// raised it (the basis of the "line L, column C" suffix).
type perr struct {
	msg string
	off int
	eof bool
}

func (e *perr) Error() string { return e.msg }

func (p *parser) fail(msg string, off int) error { return &perr{msg: msg, off: off} }

func (p *parser) eof() error { return &perr{msg: "Unfinished JSON term", off: len(p.b), eof: true} }

// badToken reports a malformed bare token the way jq's literal checker does.
func (p *parser) badToken() error {
	end := p.tokenEnd()
	msg := "Invalid numeric literal"
	if c := p.b[p.i]; c == 't' || c == 'f' || c == 'n' {
		msg = "Invalid literal"
	}
	return &perr{msg: msg, off: end, eof: end == len(p.b) && !isDelim(p.b[end-1])}
}

func isDelim(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', ',', ':', '[', ']', '{', '}', '"':
		return true
	}
	return false
}

// strEnd is the offset just past the closing quote of the string whose body
// starts at i, where jq reports string-level errors, or -1 when unterminated.
func (p *parser) strEnd(i int) int {
	for ; i < len(p.b); i++ {
		switch p.b[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return -1
}

func (p *parser) strFail(msg string) error {
	end := p.strEnd(p.i)
	if end < 0 {
		return p.eof()
	}
	return p.fail(msg, end)
}

// tokenEnd is the offset just past the delimiter that ends the token under
// the cursor, which is where jq notices a malformed literal.
func (p *parser) tokenEnd() int {
	i := p.i
	for i < len(p.b) {
		switch p.b[i] {
		case ' ', '\t', '\n', '\r', ',', ':', '[', ']', '{', '}', '"':
			return i + 1
		}
		i++
	}
	return len(p.b)
}

func (p *parser) ws() {
	for p.i < len(p.b) {
		switch p.b[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

// parseAll reads every concatenated JSON text, like jq -s.
func parseAll(b []byte) ([]*value, error) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	p := &parser{b: b}
	var out []*value
	for {
		p.ws()
		if p.i >= len(p.b) {
			return out, nil
		}
		v, err := p.value(0)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
}

func (p *parser) value(depth int) (*value, error) {
	if depth > 10000 {
		return nil, p.fail("Exceeds depth limit for parsing", p.i+1)
	}
	p.ws()
	if p.i >= len(p.b) {
		return nil, p.eof()
	}
	switch c := p.b[p.i]; {
	case c == '{':
		p.i++
		o := newObject()
		p.ws()
		if p.i < len(p.b) && p.b[p.i] == '}' {
			p.i++
			return o, nil
		}
		for {
			p.ws()
			if p.i >= len(p.b) {
				return nil, p.eof()
			}
			if p.b[p.i] != '"' {
				return nil, p.fail("Object keys must be strings", p.i+1)
			}
			k, err := p.str()
			if err != nil {
				return nil, err
			}
			p.ws()
			if p.i >= len(p.b) {
				return nil, p.eof()
			}
			if p.b[p.i] != ':' {
				return nil, p.fail("Objects must consist of key:value pairs", p.i+1)
			}
			p.i++
			v, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			o.set(k, v)
			p.ws()
			if p.i >= len(p.b) {
				return nil, p.eof()
			}
			switch p.b[p.i] {
			case ',':
				p.i++
				p.ws()
				if p.i < len(p.b) && p.b[p.i] == '}' {
					return nil, p.fail("Expected another key-value pair", p.i+1)
				}
			case '}':
				p.i++
				return o, nil
			default:
				return nil, p.fail("Expected separator between values", p.i+1)
			}
		}
	case c == '[':
		p.i++
		a := &value{k: kArray}
		p.ws()
		if p.i < len(p.b) && p.b[p.i] == ']' {
			p.i++
			return a, nil
		}
		for {
			v, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			a.arr = append(a.arr, v)
			p.ws()
			if p.i >= len(p.b) {
				return nil, p.eof()
			}
			switch p.b[p.i] {
			case ',':
				p.i++
			case ']':
				p.i++
				return a, nil
			default:
				return nil, p.fail("Expected separator between values", p.i+1)
			}
		}
	case c == '"':
		s, err := p.str()
		if err != nil {
			return nil, err
		}
		return str(s), nil
	case c == '-' && bytes.HasPrefix(p.b[p.i:], []byte("-nan")):
		p.i += 4
		return num("null"), nil
	case c == '-' && bytes.HasPrefix(p.b[p.i:], []byte("-Infinity")):
		p.i += 9
		return num("-1.7976931348623157e+308"), nil
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	}
	for _, lit := range []struct {
		t string
		v *value
	}{{"null", &value{k: kNull}}, {"true", boolean(true)}, {"false", boolean(false)},
		// jq reads these as numbers: nan prints as null, infinity as the largest double.
		{"nan", num("null")}, {"NaN", num("null")}, {"Infinity", num("1.7976931348623157e+308")}, {"infinity", num("1.7976931348623157e+308")}} {
		if strings.HasPrefix(string(p.b[p.i:]), lit.t) {
			p.i += len(lit.t)
			return lit.v, nil
		}
	}
	return nil, p.badToken()
}

func (p *parser) number() (*value, error) {
	start := p.i
	if p.b[p.i] == '-' {
		p.i++
	}
	digits := func() int {
		n := 0
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
			n++
		}
		return n
	}
	if digits() == 0 {
		return nil, p.badToken()
	}
	if p.i < len(p.b) && p.b[p.i] == '.' {
		p.i++
		if digits() == 0 {
			return nil, p.badToken()
		}
	}
	if p.i < len(p.b) && (p.b[p.i] == 'e' || p.b[p.i] == 'E') {
		p.i++
		if p.i < len(p.b) && (p.b[p.i] == '+' || p.b[p.i] == '-') {
			p.i++
		}
		if digits() == 0 {
			return nil, p.badToken()
		}
	}
	return num(canonicalNumber(string(p.b[start:p.i]))), nil
}

// canonicalNumber renders a JSON number literal as decNumber's
// to-scientific-string, which is what jq 1.7 prints for an unmodified literal.
func canonicalNumber(lit string) string {
	neg := strings.HasPrefix(lit, "-")
	lit = strings.TrimPrefix(lit, "-")
	exp := 0
	if i := strings.IndexAny(lit, "eE"); i >= 0 {
		fmt.Sscanf(strings.TrimPrefix(lit[i+1:], "+"), "%d", &exp)
		lit = lit[:i]
	}
	intPart, frac := lit, ""
	if i := strings.IndexByte(lit, '.'); i >= 0 {
		intPart, frac = lit[:i], lit[i+1:]
	}
	exp -= len(frac)
	coef := strings.TrimLeft(intPart+frac, "0")
	if coef == "" {
		coef = "0"
	}
	adjusted := exp + len(coef) - 1
	var out string
	switch {
	case exp == 0:
		out = coef
	case exp < 0 && adjusted >= -6:
		if len(coef) > -exp {
			out = coef[:len(coef)+exp] + "." + coef[len(coef)+exp:]
		} else {
			out = "0." + strings.Repeat("0", -exp-len(coef)) + coef
		}
	default:
		out = coef[:1]
		if len(coef) > 1 {
			out += "." + coef[1:]
		}
		sign := "+"
		if adjusted < 0 {
			sign = "-"
			adjusted = -adjusted
		}
		out += fmt.Sprintf("E%s%d", sign, adjusted)
	}
	if neg {
		out = "-" + out
	}
	return out
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func (p *parser) hex4() (int, bool) {
	if p.i+4 > len(p.b) {
		return 0, false
	}
	n := 0
	for _, c := range p.b[p.i : p.i+4] {
		h := hexVal(c)
		if h < 0 {
			return 0, false
		}
		n = n<<4 | h
	}
	p.i += 4
	return n, true
}

func (p *parser) str() (string, error) {
	p.i++ // opening quote
	var sb strings.Builder
	for {
		if p.i >= len(p.b) {
			return "", p.eof()
		}
		c := p.b[p.i]
		switch {
		case c == '"':
			p.i++
			return sb.String(), nil
		case c < 0x20:
			return "", p.strFail("Invalid string: control characters from U+0000 through U+001F must be escaped")
		case c == '\\':
			p.i++
			if p.i >= len(p.b) {
				return "", p.eof()
			}
			e := p.b[p.i]
			p.i++
			switch e {
			case '"', '\\', '/':
				sb.WriteByte(e)
			case 'b':
				sb.WriteByte('\b')
			case 'f':
				sb.WriteByte('\f')
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case 'u':
				r, ok := p.hex4()
				if !ok {
					return "", p.strFail("Invalid escape")
				}
				if r >= 0xD800 && r < 0xDC00 {
					if p.i+1 < len(p.b) && p.b[p.i] == '\\' && p.b[p.i+1] == 'u' {
						save := p.i
						p.i += 2
						lo, ok := p.hex4()
						if !ok || lo < 0xDC00 || lo > 0xDFFF {
							p.i = save
							return "", p.strFail("Invalid \\uXXXX\\uXXXX surrogate pair escape")
						}
						r = 0x10000 + (r-0xD800)<<10 + (lo - 0xDC00)
					} else {
						return "", p.strFail("Invalid \\uXXXX\\uXXXX surrogate pair escape")
					}
				} else if r >= 0xDC00 && r <= 0xDFFF {
					return "", p.strFail("Invalid \\uXXXX\\uXXXX surrogate pair escape")
				}
				sb.WriteRune(rune(r))
			default:
				return "", p.strFail("Invalid escape")
			}
		default:
			r, size := utf8.DecodeRune(p.b[p.i:])
			if r == utf8.RuneError && size == 1 {
				sb.WriteRune(utf8.RuneError)
			} else {
				sb.Write(p.b[p.i : p.i+size])
			}
			p.i += size
		}
	}
}

func writeString(sb *strings.Builder, s string) {
	sb.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			sb.WriteString("\\\"")
		case r == '\\':
			sb.WriteString("\\\\")
		case r == '\n':
			sb.WriteString("\\n")
		case r == '\t':
			sb.WriteString("\\t")
		case r == '\r':
			sb.WriteString("\\r")
		case r == '\b':
			sb.WriteString("\\b")
		case r == '\f':
			sb.WriteString("\\f")
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(sb, "\\u%04x", r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
}

// render prints v the way jq's default pretty printer does (two-space indent).
func render(sb *strings.Builder, v *value, indent int) {
	pad := func(n int) { sb.WriteString(strings.Repeat("  ", n)) }
	switch v.k {
	case kNull:
		sb.WriteString("null")
	case kFalse:
		sb.WriteString("false")
	case kTrue:
		sb.WriteString("true")
	case kNumber:
		sb.WriteString(v.s)
	case kString:
		writeString(sb, v.s)
	case kArray:
		if len(v.arr) == 0 {
			sb.WriteString("[]")
			return
		}
		sb.WriteString("[\n")
		for i, e := range v.arr {
			pad(indent + 1)
			render(sb, e, indent+1)
			if i < len(v.arr)-1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('\n')
		}
		pad(indent)
		sb.WriteByte(']')
	case kObject:
		if len(v.keys) == 0 {
			sb.WriteString("{}")
			return
		}
		sb.WriteString("{\n")
		for i, k := range v.keys {
			pad(indent + 1)
			writeString(sb, k)
			sb.WriteString(": ")
			render(sb, v.obj[k], indent+1)
			if i < len(v.keys)-1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('\n')
		}
		pad(indent)
		sb.WriteByte('}')
	}
}

// dump is jq's compact serialisation, used in error messages.
func dump(v *value) string {
	var sb strings.Builder
	var rec func(*value)
	rec = func(v *value) {
		switch v.k {
		case kArray:
			sb.WriteByte('[')
			for i, e := range v.arr {
				if i > 0 {
					sb.WriteByte(',')
				}
				rec(e)
			}
			sb.WriteByte(']')
		case kObject:
			sb.WriteByte('{')
			for i, k := range v.keys {
				if i > 0 {
					sb.WriteByte(',')
				}
				writeString(&sb, k)
				sb.WriteByte(':')
				rec(v.obj[k])
			}
			sb.WriteByte('}')
		default:
			render(&sb, v, 0)
		}
	}
	rec(v)
	return sb.String()
}

// truncDump is jq's error-message form of a value: type, then at most 14 bytes
// of its dump with a trailing "..." when cut.
func truncDump(v *value) string {
	s := dump(v)
	if len(s) > 14 {
		s = s[:11] + "..."
	}
	return typeName(v) + " (" + s + ")"
}
