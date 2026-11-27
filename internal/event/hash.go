// Text hashing keeps trigger retries idempotent across reconnects.
package event

import (
	"crypto/sha256"
	"encoding/hex"
)

func HashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}
