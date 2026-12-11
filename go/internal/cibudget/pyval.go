package cibudget

// Python value semantics the shell helper's embedded script used: truthiness,
// int() coercion and str() rendering.

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode"
)

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case *big.Int:
		return x.Sign() != 0
	case float64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case *pyDict:
		return len(x.keys) > 0
	}
	return true
}

type intResult int

const (
	intOK intResult = iota
	intSkip
	intFatal
)

// pyInt is int(v) for a JSON value: ok, a ValueError or TypeError that the
// script catches, or an uncaught error such as OverflowError.
func pyInt(v any) (*big.Int, intResult) {
	switch x := v.(type) {
	case bool:
		if x {
			return big.NewInt(1), intOK
		}
		return big.NewInt(0), intOK
	case *big.Int:
		return x, intOK
	case float64:
		if math.IsNaN(x) {
			return nil, intSkip
		}
		if math.IsInf(x, 0) {
			return nil, intFatal
		}
		n, _ := new(big.Float).SetFloat64(math.Trunc(x)).Int(nil)
		return n, intOK
	case string:
		return parsePyIntString(x)
	}
	return nil, intSkip
}

func isPySpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x1c, 0x1d, 0x1e, 0x1f, 0x85:
		return true
	}
	return r > 0x7f && unicode.IsSpace(r)
}

func parsePyIntString(s string) (*big.Int, intResult) {
	s = strings.TrimFunc(s, isPySpace)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" {
		return nil, intSkip
	}
	var digits strings.Builder
	prevDigit := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			digits.WriteByte(c)
			prevDigit = true
		case c == '_' && prevDigit && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			prevDigit = false
		default:
			return nil, intSkip
		}
	}
	n, ok := new(big.Int).SetString(digits.String(), 10)
	if !ok {
		return nil, intSkip
	}
	if neg {
		n.Neg(n)
	}
	return n, intOK
}

// pyStr is str(v) for a JSON value.
func pyStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return pyRepr(v)
}

func pyRepr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case *big.Int:
		return x.String()
	case float64:
		return floatRepr(x)
	case string:
		return strRepr(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = pyRepr(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *pyDict:
		parts := make([]string, len(x.keys))
		for i, k := range x.keys {
			parts[i] = strRepr(k) + ": " + pyRepr(x.m[k])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return ""
}

func floatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case f == 0:
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	e := strconv.FormatFloat(f, 'e', -1, 64) // d.ddde+XX, shortest round trip
	neg := strings.HasPrefix(e, "-")
	e = strings.TrimPrefix(e, "-")
	mant, expStr, _ := strings.Cut(e, "e")
	exp, _ := strconv.Atoi(expStr)
	digs := strings.Replace(mant, ".", "", 1)
	decpt := exp + 1
	var out string
	switch {
	case decpt > 16 || decpt < -3:
		out = digs[:1]
		if len(digs) > 1 {
			out += "." + digs[1:]
		}
		sign := "+"
		if exp < 0 {
			sign = "-"
			exp = -exp
		}
		out += "e" + sign + pad2(exp)
	case decpt <= 0:
		out = "0." + strings.Repeat("0", -decpt) + digs
	case decpt >= len(digs):
		out = digs + strings.Repeat("0", decpt-len(digs)) + ".0"
	default:
		out = digs[:decpt] + "." + digs[decpt:]
	}
	if neg {
		out = "-" + out
	}
	return out
}

func pad2(n int) string {
	s := strconv.Itoa(n)
	if len(s) < 2 {
		s = "0" + s
	}
	return s
}

func strRepr(s string) string {
	quote := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, "\"") {
		quote = '"'
	}
	var sb strings.Builder
	sb.WriteByte(quote)
	for _, r := range s {
		switch {
		case r == rune(quote) || r == '\\':
			sb.WriteByte('\\')
			sb.WriteRune(r)
		case r == '\n':
			sb.WriteString("\\n")
		case r == '\r':
			sb.WriteString("\\r")
		case r == '\t':
			sb.WriteString("\\t")
		case r == ' ' || (r > 0x20 && unicode.IsPrint(r)):
			sb.WriteRune(r)
		case r < 0x100:
			sb.WriteString("\\x" + hex2(int(r)))
		case r < 0x10000:
			sb.WriteString("\\u" + strings.Repeat("0", 4-len(strconv.FormatInt(int64(r), 16))) + strconv.FormatInt(int64(r), 16))
		default:
			sb.WriteString("\\U" + strings.Repeat("0", 8-len(strconv.FormatInt(int64(r), 16))) + strconv.FormatInt(int64(r), 16))
		}
	}
	sb.WriteByte(quote)
	return sb.String()
}

func hex2(n int) string {
	s := strconv.FormatInt(int64(n), 16)
	if len(s) < 2 {
		s = "0" + s
	}
	return s
}
