package chatops

import (
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	json "encoding/json/v2"
	"io"
	"net/http"

	"github.com/OXeu/shinona/internal/pinagent"
)

type feishuCallback struct {
	Type      string  `json:"type"`
	Token     string  `json:"token"`
	Challenge *string `json:"challenge"`
	Encrypt   string  `json:"encrypt"`
	Header    struct {
		Token     string `json:"token"`
		EventType string `json:"event_type"`
	} `json:"header"`
	Event struct {
		Sender struct {
			Type string `json:"sender_type"`
			ID   struct {
				OpenID string `json:"open_id"`
				UserID string `json:"user_id"`
			} `json:"sender_id"`
		} `json:"sender"`
		Message struct {
			ChatID   string `json:"chat_id"`
			ChatType string `json:"chat_type"`
			ID       string `json:"message_id"`
			Type     string `json:"message_type"`
			Content  string `json:"content"`
		} `json:"message"`
	} `json:"event"`
}

func parseFeishu(headers http.Header, body []byte, secret string) (callbackEvent, error) {
	var event feishuCallback
	if err := json.Unmarshal(body, &event); err != nil {
		return callbackEvent{}, pinagent.ErrInvalid
	}

	signed := secret != "" && validFeishuSignature(headers, body, secret)
	encrypted := event.Encrypt != ""
	if encrypted {
		decoded, err := decodeFeishu(event.Encrypt, secret)
		if err != nil {
			return callbackEvent{}, err
		}
		event = decoded
	}
	if event.Type == "url_verification" {
		if secret != "" && !matchesSecret(event.Token, secret) {
			return callbackEvent{}, pinagent.ErrUnauthorized
		}
		return callbackEvent{challenge: event.Challenge}, nil
	}
	if !signed && (encrypted || (secret != "" &&
		(headers.Get("X-Lark-Signature") != "" || !matchesSecret(event.Header.Token, secret)))) {
		return callbackEvent{}, pinagent.ErrUnauthorized
	}

	return event.inbound()
}

func (event feishuCallback) inbound() (callbackEvent, error) {
	sender, msg := event.Event.Sender, event.Event.Message
	if event.Header.EventType != "im.message.receive_v1" || (sender.Type != "" && sender.Type != "user") ||
		(msg.Type != "" && msg.Type != "text") || msg.ChatID == "" {
		return callbackEvent{}, nil
	}
	var content struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(msg.Content), &content); err != nil {
		return callbackEvent{}, pinagent.ErrInvalid
	}
	return callbackEvent{message: InboundMessage{
		Text: content.Text, SenderID: cmp.Or(sender.ID.OpenID, sender.ID.UserID), ChatID: msg.ChatID,
		MessageID: msg.ID, IsDirect: msg.ChatType == "p2p",
	}}, nil
}

func validFeishuSignature(headers http.Header, body []byte, secret string) bool {
	timestamp, nonce := headers.Get("X-Lark-Request-Timestamp"), headers.Get("X-Lark-Request-Nonce")
	if timestamp == "" || nonce == "" {
		return false
	}
	hash := sha256.New()
	_, _ = io.WriteString(hash, timestamp+nonce+secret)
	_, _ = hash.Write(body)
	return matchesSecret(headers.Get("X-Lark-Signature"), hex.EncodeToString(hash.Sum(nil)))
}

// Feishu prepends the IV to AES-CBC ciphertext and derives the key with SHA-256.
func decodeFeishu(encoded, secret string) (feishuCallback, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if secret == "" || err != nil || len(data) < 2*aes.BlockSize || len(data)%aes.BlockSize != 0 {
		return feishuCallback{}, pinagent.ErrUnauthorized
	}
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return feishuCallback{}, pinagent.ErrUnauthorized
	}
	iv, data := data[:aes.BlockSize], data[aes.BlockSize:]
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(data, data)

	var event feishuCallback
	clear := stripFeishuPadding(data)
	if clear == nil || json.Unmarshal(clear, &event) != nil || event.Encrypt != "" {
		return feishuCallback{}, pinagent.ErrUnauthorized
	}
	return event, nil
}

func stripFeishuPadding(data []byte) []byte {
	pad := int(data[len(data)-1])
	if pad == 0 || pad > aes.BlockSize {
		return nil
	}
	for _, value := range data[len(data)-pad:] {
		if int(value) != pad {
			return nil
		}
	}
	return data[:len(data)-pad]
}
