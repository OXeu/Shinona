package scfdispatch

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"
)

const (
	contentType   = "application/json; charset=utf-8"
	tc3Algorithm  = "TC3-HMAC-SHA256"
	signedHeaders = "content-type;host"
)

func signInvoke(req *http.Request, payload []byte, config Config, now time.Time) {
	timestamp := strconv.FormatInt(now.Unix(), 10)
	date := now.UTC().Format(time.DateOnly)
	scope := date + "/scf/tc3_request"
	canonical := "POST\n/\n\ncontent-type:" + contentType + "\nhost:" + req.Host + "\n\n" +
		signedHeaders + "\n" + sha256Hex(payload)
	toSign := tc3Algorithm + "\n" + timestamp + "\n" + scope + "\n" + sha256Hex([]byte(canonical))
	dateKey := hmacSHA256([]byte("TC3"+config.SecretKey), date)
	serviceKey := hmacSHA256(dateKey, "scf")
	signingKey := hmacSHA256(serviceKey, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(signingKey, toSign))

	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-TC-Action", "Invoke")
	req.Header.Set("X-TC-Version", "2018-04-16")
	req.Header.Set("X-TC-Timestamp", timestamp)
	req.Header.Set("X-TC-Region", config.Region)
	if config.SessionToken != "" {
		req.Header.Set("X-TC-Token", config.SessionToken)
	}
	req.Header.Set("Authorization", tc3Algorithm+" Credential="+config.SecretID+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)
}

func sha256Hex(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}
