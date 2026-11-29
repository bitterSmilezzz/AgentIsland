package redact

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

type span struct {
	start, end int
	kind       Kind
	value      string
}

var (
	reSecret = regexp.MustCompile("(?:sk|pk|rk)-[A-Za-z0-9]{16,}|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{25,}")
	reIDCard = regexp.MustCompile("[1-9][0-9]{5}(?:19|20)[0-9]{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12][0-9]|3[01])[0-9]{3}[0-9Xx]")
	reBank   = regexp.MustCompile("[0-9]{16,19}")
	reUSCC   = regexp.MustCompile("[0-9A-HJ-NPQRTUWXY]{2}[0-9]{6}[0-9A-HJ-NPQRTUWXY]{10}")
	rePhone  = regexp.MustCompile("1[3-9][0-9]{9}")
	reEmail  = regexp.MustCompile("[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+[.][A-Za-z]{2,}")
	reIPv4   = regexp.MustCompile("(?:[0-9]{1,3}[.]){3}[0-9]{1,3}")
	reName   = regexp.MustCompile("(?:姓名|名字|联系人|收件人|作者|我叫)[：: ]{0,3}([\\p{Han}]{2,4})")
)

// spans collects non-overlapping spans, earliest-then-longest first, and drops
// categories whose policy is off.
func (r *Redactor) spans(text string) []span {
	var out []span
	add := func(start, end int, kind Kind) {
		if start < 0 || end > len(text) || start >= end {
			return
		}
		if r.policy(kind) == PolicyOff {
			return
		}
		out = append(out, span{start, end, kind, text[start:end]})
	}
	for _, m := range reSecret.FindAllStringIndex(text, -1) {
		add(m[0], m[1], KindSecret)
	}
	for _, m := range reIDCard.FindAllStringIndex(text, -1) {
		if digitBoundary(text, m[0], m[1]) && idChecksum(text[m[0]:m[1]]) {
			add(m[0], m[1], KindIDCard)
		}
	}
	for _, m := range reUSCC.FindAllStringIndex(text, -1) {
		if digitBoundary(text, m[0], m[1]) && usccChecksum(text[m[0]:m[1]]) {
			add(m[0], m[1], KindUSCC)
		}
	}
	for _, m := range reBank.FindAllStringIndex(text, -1) {
		if digitBoundary(text, m[0], m[1]) && luhn(text[m[0]:m[1]]) {
			add(m[0], m[1], KindBankCard)
		}
	}
	for _, m := range rePhone.FindAllStringIndex(text, -1) {
		if digitBoundary(text, m[0], m[1]) {
			add(m[0], m[1], KindPhone)
		}
	}
	for _, m := range reEmail.FindAllStringIndex(text, -1) {
		add(m[0], m[1], KindEmail)
	}
	for _, m := range reIPv4.FindAllStringIndex(text, -1) {
		if digitBoundary(text, m[0], m[1]) && ipv4(text[m[0]:m[1]]) {
			add(m[0], m[1], KindIPv4)
		}
	}
	for _, m := range reName.FindAllStringSubmatchIndex(text, -1) {
		if len(m) >= 4 && m[2] >= 0 {
			add(m[2], m[3], KindName)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].start != out[j].start {
			return out[i].start < out[j].start
		}
		return out[i].end > out[j].end
	})
	keep := out[:0]
	last := -1
	for _, sp := range out {
		if sp.start < last {
			continue
		}
		keep = append(keep, sp)
		last = sp.end
	}
	return keep
}

func digitBoundary(text string, start, end int) bool {
	if start > 0 && isDigit(text[start-1]) {
		return false
	}
	if end < len(text) && isDigit(text[end]) {
		return false
	}
	return true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func luhn(s string) bool {
	if len(s) == 0 {
		return false
	}
	sum := 0
	alt := false
	for i := len(s) - 1; i >= 0; i-- {
		if !isDigit(s[i]) {
			return false
		}
		d := int(s[i] - '0')
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

func idChecksum(s string) bool {
	if len(s) != 18 {
		return false
	}
	w := [17]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	sum := 0
	for i := 0; i < 17; i++ {
		if !isDigit(s[i]) {
			return false
		}
		sum += int(s[i]-'0') * w[i]
	}
	check := "10X98765432"[sum%11]
	last := s[17]
	if last == 'x' {
		last = 'X'
	}
	return last == check
}

const usccChars = "0123456789ABCDEFGHJKLMNPQRTUWXY"

func usccChecksum(s string) bool {
	if len(s) != 18 {
		return false
	}
	w := [17]int{1, 3, 9, 27, 19, 26, 16, 17, 20, 29, 25, 13, 8, 24, 10, 30, 28}
	sum := 0
	for i := 0; i < 17; i++ {
		idx := strings.IndexByte(usccChars, s[i])
		if idx < 0 {
			return false
		}
		sum += idx * w[i]
	}
	return s[17] == usccChars[(31-sum%31)%31]
}

func ipv4(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 3 {
			return false
		}
		v := 0
		for i := 0; i < len(p); i++ {
			if !isDigit(p[i]) {
				return false
			}
			v = v*10 + int(p[i]-'0')
		}
		if v > 255 {
			return false
		}
	}
	return true
}

// Stream rewrites a token stream without ever emitting a partial entity.
// hold is the number of trailing bytes kept back between writes; it must be
// larger than the longest entity (64 covers every detector here).
type Stream struct {
	r    *Redactor
	buf  string
	hold int
}

// NewStream builds a stream with a hold-back window.
func NewStream(r *Redactor, hold int) *Stream {
	if hold <= 0 {
		hold = 64
	}
	return &Stream{r: r, hold: hold}
}

// Write accepts a chunk and returns the safe prefix (possibly empty).
func (s *Stream) Write(chunk string) string {
	s.buf += chunk
	if len(s.buf) <= s.hold {
		return ""
	}
	cut := len(s.buf) - s.hold
	for _, sp := range s.r.spans(s.buf) {
		if sp.start < cut && sp.end > cut {
			cut = sp.start
			break
		}
	}
	for cut > 0 && !utf8.RuneStart(s.buf[cut]) {
		cut--
	}
	if cut <= 0 {
		return ""
	}
	head := s.buf[:cut]
	s.buf = s.buf[cut:]
	return s.r.Redact(head).Text
}

// Flush rewrites whatever is left in the window.
func (s *Stream) Flush() string {
	out := s.r.Redact(s.buf).Text
	s.buf = ""
	return out
}
