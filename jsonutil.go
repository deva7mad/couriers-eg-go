package couriers

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// decodeJSON reads a JSON document, keeping numbers exact (json.Number).
func decodeJSON(data []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if dec.More() {
		return nil, false
	}
	return v, true
}

// dig reads a dot path ("data.state.code", "data.0.details") from decoded JSON, like Laravel's
// data_get: nil when any step is missing. An empty path is the value itself.
func dig(v any, path string) any {
	if path == "" {
		return v
	}
	for _, segment := range strings.Split(path, ".") {
		switch node := v.(type) {
		case map[string]any:
			next, ok := node[segment]
			if !ok {
				return nil
			}
			v = next
		case []any:
			i, err := strconv.Atoi(segment)
			if err != nil || i < 0 || i >= len(node) {
				return nil
			}
			v = node[i]
		default:
			return nil
		}
	}
	return v
}

// str is PHP's (string) cast of a decoded JSON value: nil is "", true is "1", false is "",
// numbers keep their digits, arrays and objects are "".
func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		if f, err := x.Float64(); err == nil && !strings.ContainsAny(string(x), "eE") && strings.Contains(string(x), ".") && f == math.Trunc(f) {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
		return string(x)
	case bool:
		if x {
			return "1"
		}
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return ""
}

// truthy is PHP's truthiness of a decoded JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != "" && x != "0"
	case bool:
		return x
	case json.Number:
		f, err := x.Float64()
		return err == nil && f != 0
	case float64:
		return x != 0
	case int:
		return x != 0
	case map[string]any:
		return len(x) > 0
	case []any:
		return len(x) > 0
	}
	return true
}

// numeric is PHP's is_numeric for a decoded JSON value.
func numeric(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil && strings.TrimSpace(x) != ""
	}
	return 0, false
}

// isScalar is PHP's is_scalar.
func isScalar(v any) bool {
	switch v.(type) {
	case string, bool, json.Number, float64, int, int64:
		return true
	}
	return false
}

// rawURLEncode is PHP's rawurlencode: everything but A-Z a-z 0-9 - _ . ~ is percent-encoded.
func rawURLEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)|0x100, 16)[1:]))
		}
	}
	return b.String()
}

// cut keeps at most n characters (runes), as mb_substr($s, 0, $n).
func cut(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// noted joins the non-empty parts, the waybill note (when there is one) ahead of the text.
func noted(note, text, separator string) string {
	parts := make([]string, 0, 2)
	for _, part := range []string{strings.TrimSpace(note), strings.TrimSpace(text)} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, separator)
}

// firstNonEmpty is PHP's `$a ?: $b ?: …` over strings.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func jsonInt(n int64) string { return strconv.FormatInt(n, 10) }

var bracketed = regexp.MustCompile(`\([^)]*\)`)

// plainPlaceName evens out a place name for matching a typed town to a carrier's list: lower
// case, Arabic spelling evened out (أ/إ/آ/ٱ → ا, ة → ه, ى → ي, ؤ → و, ئ → ي, no diacritics, no
// tatweel, no hamza), bracketed asides dropped, anything but letters and digits a single space.
func plainPlaceName(name string) string {
	name = bracketed.ReplaceAllString(strings.ToLower(name), " ")
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 0x064B && r <= 0x0652, r == 0x0640, r == 0x0621:
			continue
		case r == 'أ' || r == 'إ' || r == 'آ' || r == 'ٱ':
			r = 'ا'
		case r == 'ة':
			r = 'ه'
		case r == 'ى' || r == 'ئ':
			r = 'ي'
		case r == 'ؤ':
			r = 'و'
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		} else {
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// localPhone is a number in the local 11-digit form (01xxxxxxxxx) when it carries the +20 prefix.
func localPhone(phone string) string {
	var b strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if strings.HasPrefix(digits, "20") && len(digits) == 12 {
		return "0" + digits[2:]
	}
	return digits
}

// roundTo rounds half away from zero to the given decimals, as PHP's round().
func roundTo(value float64, decimals int) float64 {
	scale := math.Pow(10, float64(decimals))
	return math.Round(cleanFloat(value*scale)) / scale
}

// cleanFloat drops float noise below 1e-9 so that 1227.4999999999998 rounds like 1227.5 would in
// decimal arithmetic.
func cleanFloat(value float64) float64 {
	return math.Round(value*1e9) / 1e9
}

// parseTime reads a timestamp the way the PHP package does: epoch seconds or milliseconds, or a
// date string (RFC 3339, "2006-01-02 15:04:05", "2006-01-02"). The zero time when it can't.
func parseTime(v any, loc *time.Location) time.Time {
	if v == nil {
		return time.Time{}
	}
	if f, ok := numeric(v); ok {
		if _, isString := v.(string); !isString || f != 0 {
			n := int64(f)
			if n > 9_999_999_999 {
				return time.UnixMilli(n).UTC()
			}
			return time.Unix(n, 0).UTC()
		}
	}
	text, ok := v.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return time.Time{}
	}
	if loc == nil {
		loc = time.UTC
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z0700", "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, strings.TrimSpace(text), loc); err == nil {
			return t
		}
	}
	return time.Time{}
}

// compact drops the keys whose value is nil (PHP's array_filter($a, fn ($v) => $v !== null)).
func compact(m map[string]any) map[string]any {
	for k, v := range m {
		if v == nil {
			delete(m, k)
		}
	}
	return m
}

// compactEmpty drops nil and "" values.
func compactEmpty(m map[string]any) map[string]any {
	for k, v := range m {
		if v == nil || v == "" {
			delete(m, k)
		}
	}
	return m
}

// orNil is nil for an empty string, so the key is dropped from a request body.
func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}
