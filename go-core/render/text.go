package render

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// headerAllowed is the RFC 7230 ttext subset. Non-ASCII must be encoded:
// implementations such as URLSession silently drop it, and the recipient then
// receives the title with every Chinese character missing.
func headerAllowed(c rune) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
		return true
	}
	switch c {
	case '!', '"', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

// queryAllowed is the RFC 3986 unreserved set. It must not be reused for
// header values: headers allow & # % +, and leaving those raw in a query is
// parameter injection once the body carries a real command.
func queryAllowed(c rune) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
		return true
	}
	return c == '-' || c == '.' || c == '_' || c == '~'
}

func percentEncode(text string, allowed func(rune) bool, space string) string {
	var out strings.Builder
	out.Grow(len(text))
	for _, c := range text {
		if allowed(c) {
			out.WriteRune(c)
		} else if c == ' ' {
			out.WriteString(space)
		} else {
			var buffer [4]byte
			size := utf8.EncodeRune(buffer[:], c)
			for i := 0; i < size; i++ {
				out.WriteString("%")
				out.WriteString(strings.ToUpper(hexByte(buffer[i])))
			}
		}
	}
	return out.String()
}

func hexByte(value byte) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[value>>4], digits[value&0xf]})
}

// HeaderValue percent-encodes into pure ASCII with %20 for spaces.
func HeaderValue(text string) string {
	return percentEncode(text, headerAllowed, "%20")
}

// QueryValue encodes a query component, using %20 for spaces.
func QueryValue(text string) string {
	return percentEncode(text, queryAllowed, "%20")
}

// FormValue is QueryValue with + for spaces, per x-www-form-urlencoded.
func FormValue(text string) string {
	return strings.ReplaceAll(QueryValue(text), "%20", "+")
}

// JSONString returns a quoted JSON string literal. Escaping is written out
// rather than assembled: one bare quote or newline in the body would make the
// whole payload invalid, and the receiver only answers with an opaque 4xx.
func JSONString(text string) string {
	var out strings.Builder
	out.Grow(len(text) + 2)
	out.WriteByte('"')
	for _, c := range text {
		switch c {
		case '"':
			out.WriteString(string([]byte{'\\', '"'}))
		case '\\':
			out.WriteString("\\\\")
		case '\n':
			out.WriteString("\\n")
		case '\r':
			out.WriteString("\\r")
		case '\t':
			out.WriteString("\\t")
		default:
			if c < 0x20 {
				out.WriteString("\\u")
				const digits = "0123456789ABCDEF"
				value := uint32(c)
				out.WriteByte(digits[(value>>12)&0xf])
				out.WriteByte(digits[(value>>8)&0xf])
				out.WriteByte(digits[(value>>4)&0xf])
				out.WriteByte(digits[value&0xf])
			} else {
				out.WriteRune(c)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

// DroppingJSONQuotes strips the outer quotes of a JSON string literal so a
// template can splice the raw text in.
func DroppingJSONQuotes(text string) string {
	if len(text) >= 2 && strings.HasPrefix(text, "\"") && strings.HasSuffix(text, "\"") {
		return text[1 : len(text)-1]
	}
	return text
}

// DurationShort renders "3分" / "2小时" the way the island copy does.
func DurationShort(seconds float64) string {
	value := int64(seconds)
	if value < 0 {
		value = 0
	}
	if value < 60 {
		return strconv.FormatInt(value, 10) + "秒"
	}
	minutes := value / 60
	if minutes < 60 {
		return strconv.FormatInt(minutes, 10) + "分"
	}
	hours := minutes / 60
	if hours < 24 {
		return strconv.FormatInt(hours, 10) + "小时"
	}
	return strconv.FormatInt(hours/24, 10) + "天"
}

// FirstChars keeps the first n runes.
func FirstChars(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

// UTF8Clip keeps whole runes while staying within a byte budget.
func UTF8Clip(text string, limit int) string {
	bytes := 0
	var out strings.Builder
	for _, c := range text {
		size := utf8.RuneLen(c)
		if bytes+size > limit {
			break
		}
		bytes += size
		out.WriteRune(c)
	}
	return out.String()
}
