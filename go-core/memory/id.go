package memory

import (
	"crypto/sha256"
	"encoding/hex"
)

// shortHash is the id shape: long enough that two different notes do not
// collide, short enough to type when a note has to be forgotten by hand.
func shortHash(text string) string {
	digest := sha256.Sum256([]byte(text))
	return hex.EncodeToString(digest[:8])
}
