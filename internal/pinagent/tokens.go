package pinagent

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
)

func GenerateToken(prefix string) (raw string, hash string) {
	var entropy [32]byte
	rand.Read(entropy[:])
	raw = prefix + base64.RawURLEncoding.EncodeToString(entropy[:])
	return raw, HashToken(raw)
}

func HashToken(raw string) string {
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:])
}

// MatchToken verifies a raw token against its stored SHA-256 digest.
func MatchToken(raw, hash string) bool {
	return subtle.ConstantTimeCompare([]byte(HashToken(raw)), []byte(hash)) == 1
}
