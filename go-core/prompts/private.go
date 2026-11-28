package prompts

import (
	"net/url"
	"strings"
	"unicode"
)

// KnownPrivate matches the credential shapes the Rust side already recognises.
// It is deliberately narrow: a miss is not proof the text is safe.
func KnownPrivate(text string) bool {
	lower := strings.ToLower(text)
	for _, prefix := range []string{"sk-", "sk_", "ghp_", "github_pat_", "akia", "xoxb-"} {
		offset := 0
		for {
			index := strings.Index(lower[offset:], prefix)
			if index < 0 {
				break
			}
			start := offset + index
			boundary := start == 0 || !isAlnum(lower[start-1])
			if boundary && tokenTail(lower[start+len(prefix):]) >= 12 {
				return true
			}
			offset = start + len(prefix)
		}
	}
	for _, line := range strings.Split(lower, "\n") {
		var key, value string
		if left, right, ok := strings.Cut(line, "="); ok {
			key, value = left, right
		} else if left, right, ok := strings.Cut(line, ":"); ok {
			key, value = left, right
		} else {
			continue
		}
		key = strings.Trim(key, " \"'\x60")
		value = strings.Trim(value, " \"'\x60")
		if value == "" || strings.HasPrefix(value, "$") ||
			strings.HasPrefix(value, "env:") || strings.HasPrefix(value, "process.env") {
			continue
		}
		for _, name := range []string{"api_key", "apikey", "password", "access_token", "secret"} {
			if key == name || strings.HasSuffix(key, "_"+name) {
				return true
			}
		}
	}
	if strings.Contains(lower, "private key") || strings.Contains(lower, "authorization:") ||
		strings.Contains(lower, "bearer ") {
		return true
	}
	for _, part := range strings.Fields(text) {
		parsed, err := url.Parse(part)
		if err != nil || parsed.Scheme == "" {
			continue
		}
		if parsed.User != nil && (parsed.User.Username() != "" || hasPassword(parsed.User)) {
			return true
		}
		for key, values := range parsed.Query() {
			switch key {
			case "token", "access_token", "key", "secret":
				for _, value := range values {
					if value != "" {
						return true
					}
				}
			}
		}
	}
	return false
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func tokenTail(text string) int {
	count := 0
	for _, c := range []byte(text) {
		if !isAlnum(c) && c != '_' && c != '-' {
			break
		}
		count++
	}
	return count
}

func hasPassword(user *url.Userinfo) bool {
	_, ok := user.Password()
	return ok
}

var _ = unicode.IsControl
