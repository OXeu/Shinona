package notify

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"io"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
)

const (
	webPushSaltSize     = 16
	webPushPublicSize   = 65
	webPushAuthSize     = 16
	webPushRecordSize   = 4096
	webPushHeaderSize   = webPushSaltSize + 4 + 1 + webPushPublicSize
	maxWebPushPlaintext = webPushRecordSize - webPushHeaderSize - 1 - 16
)

var errWebPushPayloadSize = errors.New("web push payload exceeds the encrypted record size limit")

// GenerateVAPIDKeys returns an uncompressed P-256 point and a 32-byte private scalar in unpadded base64url.
func GenerateVAPIDKeys() (publicKeyB64URL, privateKeyB64URL string, err error) {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(key.Bytes()), nil
}

// ValidateVAPIDKeys checks that the base64url keys form a matching P-256 pair.
func ValidateVAPIDKeys(publicKey, privateKey string) error {
	_, _, err := parseVAPIDKeys(publicKey, privateKey)
	return err
}

func parseVAPIDKeys(publicKey, privateKey string) (*ecdsa.PrivateKey, []byte, error) {
	scalar, err := decodeWebPushKey(privateKey, 32)
	if err != nil {
		return nil, nil, errors.New("invalid VAPID private key")
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), scalar)
	if err != nil {
		return nil, nil, errors.New("invalid VAPID private key")
	}
	public, err := decodeWebPushKey(publicKey, webPushPublicSize)
	if err != nil {
		return nil, nil, errors.New("invalid VAPID public key")
	}
	expected, err := key.PublicKey.Bytes()
	if err != nil || !bytes.Equal(public, expected) {
		return nil, nil, errors.New("VAPID public key does not match the private key")
	}
	return key, public, nil
}

func vapidAuthorization(endpoint *url.URL, publicKey, privateKey, subject string, now time.Time) (string, error) {
	key, public, err := parseVAPIDKeys(publicKey, privateKey)
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(struct {
		Audience   string `json:"aud"`
		Expiration int64  `json:"exp"`
		Subject    string `json:"sub"`
	}{endpoint.Scheme + "://" + endpoint.Host, now.Add(12 * time.Hour).Unix(), subject})
	if err != nil {
		return "", errors.New("could not encode VAPID claims")
	}
	encode := base64.RawURLEncoding.EncodeToString
	token := encode([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + encode(claims)
	hash := sha256.Sum256([]byte(token))
	r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
	if err != nil {
		return "", errors.New("could not sign VAPID token")
	}
	var signature [64]byte
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return "vapid t=" + token + "." + encode(signature[:]) + ", k=" + encode(public), nil
}

func decodeWebPushKey(value string, size int) ([]byte, error) {
	encoding := base64.RawURLEncoding
	if strings.HasSuffix(value, "=") {
		encoding = base64.URLEncoding
	}
	if len(value) != encoding.EncodedLen(size) || strings.ContainsAny(value, "\r\n") {
		return nil, errors.New("invalid base64url key")
	}
	decoded, err := encoding.Strict().DecodeString(value)
	if err != nil || len(decoded) != size {
		return nil, errors.New("invalid base64url key")
	}
	return decoded, nil
}

func encryptWebPushPayload(plaintext, uaPublicKey, authSecret []byte) ([]byte, error) {
	if len(plaintext) > maxWebPushPlaintext {
		return nil, errWebPushPayloadSize
	}
	if len(authSecret) != webPushAuthSize {
		return nil, errors.New("invalid Web Push authentication secret")
	}
	curve := ecdh.P256()
	subscriber, err := curve.NewPublicKey(uaPublicKey)
	if err != nil {
		return nil, errors.New("invalid Web Push P-256 public key")
	}
	sender, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := sender.ECDH(subscriber)
	if err != nil {
		return nil, err
	}
	senderPublicKey := sender.PublicKey().Bytes()
	var salt [webPushSaltSize]byte
	_, _ = rand.Read(salt[:])
	gcm, nonce, err := webPushCipher(shared, authSecret, salt[:], uaPublicKey, senderPublicKey)
	if err != nil {
		return nil, err
	}

	record := make([]byte, webPushHeaderSize, webPushHeaderSize+len(plaintext)+1+gcm.Overhead())
	copy(record, salt[:])
	binary.BigEndian.PutUint32(record[webPushSaltSize:], webPushRecordSize)
	record[20] = byte(len(senderPublicKey))
	copy(record[21:], senderPublicKey)
	padded := make([]byte, len(plaintext)+1)
	copy(padded, plaintext)
	padded[len(plaintext)] = 0x02 // Final record delimiter.
	return gcm.Seal(record, nonce, padded, nil), nil
}

func webPushCipher(shared, authSecret, salt, subscriberPublicKey, senderPublicKey []byte) (cipher.AEAD, []byte, error) {
	// RFC 8291 binds the IKM to both peers. RFC 8188 derives distinct key and nonce values.
	info := []byte("WebPush: info\x00")
	info = append(info, subscriberPublicKey...)
	info = append(info, senderPublicKey...)
	var ikm [32]byte
	if _, err := io.ReadFull(hkdf.New(sha256.New, shared, authSecret, info), ikm[:]); err != nil {
		return nil, nil, err
	}
	prk := hkdf.Extract(sha256.New, ikm[:], salt)
	var cek [16]byte
	if _, err := io.ReadFull(hkdf.Expand(sha256.New, prk, []byte("Content-Encoding: aes128gcm\x00")), cek[:]); err != nil {
		return nil, nil, err
	}
	var nonce [12]byte
	if _, err := io.ReadFull(hkdf.Expand(sha256.New, prk, []byte("Content-Encoding: nonce\x00")), nonce[:]); err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(cek[:])
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	return gcm, nonce[:], err
}
