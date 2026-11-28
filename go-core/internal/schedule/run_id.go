package schedule

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// RunID identifies one persisted attempt, including retries and replacements.
type RunID [16]byte

func newRunID() *RunID {
	var id RunID
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return &id
}

func parseRunID(text string) (RunID, bool) {
	var id RunID
	switch len(text) {
	case 45:
		if !strings.HasPrefix(text, "urn:uuid:") {
			return id, false
		}
		text = text[9:]
	case 38:
		if text[0] != '{' || text[37] != '}' {
			return id, false
		}
		text = text[1:37]
	}
	switch len(text) {
	case 32:
	case 36:
		if text[8] != '-' || text[13] != '-' || text[18] != '-' || text[23] != '-' {
			return id, false
		}
		text = text[:8] + text[9:13] + text[14:18] + text[19:23] + text[24:]
	default:
		return id, false
	}
	_, err := hex.Decode(id[:], []byte(text))
	return id, err == nil
}

func (id RunID) String() string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}
