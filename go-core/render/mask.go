package render

import "strings"

// Masked keeps two characters at each end and replaces the middle with bullets
// (at most twelve). It is for display only and never for logs.
func Masked(value string) string {
	chars := []rune(value)
	if len(chars) <= 4 {
		count := len(chars)
		if count == 0 {
			count = 1
		}
		return strings.Repeat("•", count)
	}
	head := string(chars[:2])
	tail := string(chars[len(chars)-2:])
	middle := len(chars) - 4
	if middle > 12 {
		middle = 12
	}
	return head + strings.Repeat("•", middle) + tail
}

// maskToken keeps two characters at each end around three bullets, for high
// entropy fragments inside a URL path.
func maskToken(token string) string {
	chars := []rune(token)
	head := string(chars[:min(2, len(chars))])
	start := len(chars) - 2
	if start < 0 {
		start = 0
	}
	tail := string(chars[start:])
	return head + "•••" + tail
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// SensitiveHeader marks the headers whose values must be masked in a preview.
func SensitiveHeader(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "authorization") || strings.Contains(lower, "token") ||
		strings.Contains(lower, "key") || lower == "x-webhook-key"
}

// LooksLikeToken recognises a credential-shaped fragment: sixteen or more
// alphanumerics. A user-chosen short ntfy topic never matches.
func LooksLikeToken(text string) bool {
	if len([]rune(text)) < 16 {
		return false
	}
	for _, c := range text {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// MaskedURL hides credentials in a URL. Leaking a full URL is the most common
// way a key escapes, so previews and logs both go through this.
func MaskedURL(url string) string {
	if index := strings.Index(url, "/bot/v2/hook/"); index >= 0 {
		return url[:index+len("/bot/v2/hook/")] + "••••••"
	}
	out := url
	for _, query := range []string{"access_token", "token", "sendkey", "key", "webhook"} {
		needle := query + "="
		from := 0
		for {
			relative := strings.Index(out[from:], needle)
			if relative < 0 {
				break
			}
			valueStart := from + relative + len(needle)
			valueEnd := len(out)
			if amp := strings.Index(out[valueStart:], "&"); amp >= 0 {
				valueEnd = valueStart + amp
			}
			value := out[valueStart:valueEnd]
			if value == "" {
				from = valueEnd
				continue
			}
			replacement := Masked(value)
			out = out[:valueStart] + replacement + out[valueEnd:]
			from = valueStart + len(replacement)
		}
	}
	// One rule covers both the host and the path: some services put the key in
	// the first host label, others in a path segment, and the help text tells
	// users to paste the whole address in.
	segments := []string{}
	for _, segment := range strings.Split(out, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	if len(segments) < 2 {
		return out
	}
	var tokens []string
	for _, segment := range segments[1:] {
		for _, part := range strings.FieldsFunc(segment, func(r rune) bool { return strings.ContainsRune(".?=&:", r) }) {
			if LooksLikeToken(part) {
				tokens = append(tokens, part)
				break
			}
		}
	}
	for _, token := range tokens {
		out = strings.ReplaceAll(out, token, maskToken(token))
	}
	return out
}
