package mailbox

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// ThreadOf names the thread of a message: its first ancestor, else its reply target, else itself.
func ThreadOf(identity, references, inReplyTo, messageID string) string {
	root := FirstMessageID(references)
	if root == "" {
		root = FirstMessageID(inReplyTo)
	}
	if root == "" {
		root = FirstMessageID(messageID)
	}
	if root == "" {
		return identity
	}
	return "t" + Fingerprint(root)
}

// Fingerprint returns a short stable digest of a message identifier.
func Fingerprint(messageID string) string {
	sum := sha256.Sum256([]byte(messageID))
	return hex.EncodeToString(sum[:16])
}

// FirstMessageID returns the first identifier between angle brackets in a header, or the empty string.
func FirstMessageID(text string) string {
	start := strings.IndexByte(text, '<')
	if start < 0 {
		return ""
	}
	end := strings.IndexByte(text[start:], '>')
	if end < 0 {
		return ""
	}
	return text[start : start+end+1]
}
