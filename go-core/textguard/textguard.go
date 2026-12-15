// Package textguard is the single cleaning gate for untrusted free text.
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/text_guard.rs.
//
// Sources are webhook /notify, /event text and /session self-reported action
// text — any local process can post it; destinations are the UI (which has its
// own escapeHtml), macOS notification bodies, audit/report exports and the
// terminal. Cleaning happens once at the entry and every surface inherits it.
//
// Three things it guards:
//  1. ANSI/control injection: C0/C1 controls are commands in a terminal. Keep
//     only \n and \t for layout; strip everything else.
//  2. Bidirectional overrides (Trojan Source, U+202A–U+202E / U+2066–U+2069):
//     they can make "allow" look like "deny" on screen. Reject the whole text
//     rather than clean it — the caller must know it was hostile input.
//  3. Unbounded growth: truncate by character count (Chinese counts per char).
//
// Strip only, never escape — HTML escaping is the display layer's job.
package textguard

import (
	"errors"
	"unicode/utf8"
)

// Lim its for the /notify and /event fields.
const (
	AgentLimit   = 120
	MessageLimit = 2000
	DetailLimit  = 4000
)

// ErrBidirectionalOverride is the fixed refusal: bidirectional override
// controls are present. It never carries the original text.
var ErrBidirectionalOverride = errors.New("bidirectional_override")

func isBidirectionalOverride(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

func isStripped(r rune) bool {
	if r < 0x80 {
		// C0: ESC (the head of an ANSI sequence), \r, \0, ... keep only \n and \t.
		return r < 0x20 && r != '\n' && r != '\t' || r == 0x7f
	}
	// C1 (U+0080–U+009F, including single-character CSI 0x9B), invisible
	// direction/zero-width marks, and the BOM (U+FEFF, no readable purpose).
	return (r >= 0x80 && r <= 0x9F) || r == 0x200E || r == 0x200F ||
		(r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0xFEFF
}

// SanitizeText cleans one untrusted text: a bidirectional override rejects the
// whole input; other control characters are stripped; the result is capped at
// maxChars characters.
func SanitizeText(raw string, maxChars int) (string, error) {
	for _, r := range raw {
		if isBidirectionalOverride(r) {
			return "", ErrBidirectionalOverride
		}
	}
	out := make([]byte, 0, len(raw))
	count := 0
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRuneInString(raw[i:])
		i += size
		if isStripped(r) {
			continue
		}
		if count >= maxChars {
			break
		}
		out = utf8.AppendRune(out, r)
		count++
	}
	return string(out), nil
}
