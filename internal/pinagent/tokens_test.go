package pinagent

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestTokens(t *testing.T) {
	raw, hash := GenerateToken("pin_")
	encoded, ok := strings.CutPrefix(raw, "pin_")
	bytes, err := base64.RawURLEncoding.DecodeString(encoded)
	if !ok || err != nil || len(bytes) != 32 || len(hash) != 64 || HashToken(raw) != hash {
		t.Fatal("unexpected token format")
	}
	if !MatchToken(raw, hash) || MatchToken(raw+"x", hash) || MatchToken(raw, "") {
		t.Fatal("unexpected token verification")
	}
	other, otherHash := GenerateToken("pin_")
	if raw == other || hash == otherHash {
		t.Fatal("repeated token")
	}
}

func TestCredentialsAreOmittedFromJSON(t *testing.T) {
	const secret = "private-value"
	for _, value := range []any{
		Agent{A2ATokenHash: secret}, A2APeer{AuthToken: secret}, Webhook{TokenHash: secret, Secret: secret},
	} {
		encoded, err := json.Marshal(value)
		if err != nil || strings.Contains(string(encoded), secret) {
			t.Errorf("%T did not serialize safely: %v", value, err)
		}
	}
}
