package preview

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

var errInvalidToken = errors.New("invalid or expired preview token")

const maxTokenLength = 4096

type tokenClaims struct {
	Owner     string    `json:"owner"`
	SessionID string    `json:"session"`
	Port      int       `json:"port"`
	Expires   time.Time `json:"exp"`
	Audience  string    `json:"aud"`
}

func (s *Service) issueTokenAccess(owner, sessionID string, port int) (PreviewAccess, error) {
	origin, err := ParseOrigin(s.PreviewOrigin)
	if err != nil {
		return PreviewAccess{}, err
	}
	expires := s.now().Add(tokenTTL).UTC()
	data, err := json.Marshal(tokenClaims{
		Owner: owner, SessionID: sessionID, Port: port, Expires: expires, Audience: origin.String(),
	})
	if err != nil {
		return PreviewAccess{}, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(data)
	token := encoded + "." + base64.RawURLEncoding.EncodeToString(s.sign(encoded))
	if len(token) > maxTokenLength {
		return PreviewAccess{}, errInvalidToken
	}
	return PreviewAccess{Mode: "isolated_origin", URL: origin.String() + isolatedPrefix + token + "/", Port: port, ExpiresAt: expires}, nil
}

func (s *Service) verifyToken(token, audience string) (tokenClaims, error) {
	var claims tokenClaims
	encoded, sig, ok := strings.Cut(token, ".")
	if !ok || len(token) > maxTokenLength || len(sig) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return claims, errInvalidToken
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(sig)
	if err != nil || !hmac.Equal(signature, s.sign(encoded)) {
		return claims, errInvalidToken
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || json.Unmarshal(data, &claims) != nil || claims.Owner == "" || claims.SessionID == "" ||
		!sandbox.ValidPreviewPort(claims.Port) || claims.Audience != audience || !s.now().Before(claims.Expires) {
		return tokenClaims{}, errInvalidToken
	}
	return claims, nil
}

func (s *Service) sign(data string) []byte {
	key := s.SigningSecret
	if len(key) == 0 {
		s.secretOnce.Do(func() { _, _ = rand.Read(s.secret[:]) })
		key = s.secret[:]
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}
