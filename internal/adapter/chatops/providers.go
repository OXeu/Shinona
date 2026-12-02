package chatops

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	json "encoding/json/v2"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
)

type callbackEvent struct {
	message   InboundMessage
	challenge *string
}

func parseCallback(ch pinagent.ChatOpsChannel, headers http.Header, body []byte, now time.Time) (callbackEvent, error) {
	switch ch.Provider {
	case telegram:
		return parseTelegram(headers, body, ch.SigningSecret)
	case feishu:
		return parseFeishu(headers, body, ch.SigningSecret)
	case slack:
		return parseSlack(headers, body, ch.SigningSecret, now)
	default:
		return callbackEvent{}, pinagent.ErrInvalid
	}
}

type telegramUpdate struct {
	ID      int64 `json:"update_id"`
	Message struct {
		ID   int64  `json:"message_id"`
		Text string `json:"text"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		From struct {
			ID    int64 `json:"id"`
			IsBot bool  `json:"is_bot"`
		} `json:"from"`
	} `json:"message"`
}

func (update telegramUpdate) inbound() InboundMessage {
	msg := update.Message
	if msg.From.IsBot || msg.From.ID == 0 || msg.Chat.ID == 0 {
		return InboundMessage{}
	}
	var messageID string
	if msg.ID != 0 {
		messageID = strconv.FormatInt(msg.ID, 10)
	}
	return InboundMessage{
		Text: msg.Text, SenderID: strconv.FormatInt(msg.From.ID, 10), ChatID: strconv.FormatInt(msg.Chat.ID, 10),
		MessageID: messageID, IsDirect: msg.Chat.Type == "private",
	}
}

func parseTelegram(headers http.Header, body []byte, secret string) (callbackEvent, error) {
	if secret != "" && !matchesSecret(headers.Get("X-Telegram-Bot-Api-Secret-Token"), secret) {
		return callbackEvent{}, pinagent.ErrUnauthorized
	}
	var update telegramUpdate
	if err := json.Unmarshal(body, &update); err != nil {
		return callbackEvent{}, pinagent.ErrInvalid
	}
	return callbackEvent{message: update.inbound()}, nil
}

type slackCallback struct {
	Type      string  `json:"type"`
	Challenge *string `json:"challenge"`
	Event     struct {
		Type        string `json:"type"`
		Subtype     string `json:"subtype"`
		User        string `json:"user"`
		BotID       string `json:"bot_id"`
		Channel     string `json:"channel"`
		ChannelType string `json:"channel_type"`
		Text        string `json:"text"`
		ThreadTS    string `json:"thread_ts"`
		TS          string `json:"ts"`
	} `json:"event"`
}

func parseSlack(headers http.Header, body []byte, secret string, now time.Time) (callbackEvent, error) {
	if secret != "" && !validSlackSignature(headers, body, secret, now) {
		return callbackEvent{}, pinagent.ErrUnauthorized
	}
	var event slackCallback
	if err := json.Unmarshal(body, &event); err != nil {
		return callbackEvent{}, pinagent.ErrInvalid
	}
	if event.Type == "url_verification" {
		return callbackEvent{challenge: event.Challenge}, nil
	}
	msg := event.Event
	if event.Type != "event_callback" || (msg.Type != "app_mention" && msg.Type != "message") ||
		msg.BotID != "" || msg.Subtype == "bot_message" || msg.Channel == "" {
		return callbackEvent{}, nil
	}
	return callbackEvent{message: InboundMessage{
		Text: msg.Text, SenderID: msg.User, ChatID: msg.Channel, IsDirect: msg.ChannelType == "im",
		MessageID: cmp.Or(msg.ThreadTS, msg.TS),
	}}, nil
}

func validSlackSignature(headers http.Header, body []byte, secret string, now time.Time) bool {
	timestamp := headers.Get("X-Slack-Request-Timestamp")
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	const tolerance = 5 * time.Minute
	signedAt := time.Unix(seconds, 0)
	if signedAt.Before(now.Add(-tolerance)) || signedAt.After(now.Add(tolerance)) {
		return false
	}
	signature, ok := strings.CutPrefix(headers.Get("X-Slack-Signature"), "v0=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, "v0:"+timestamp+":")
	_, _ = mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

func matchesSecret(got, secret string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(secret)) == 1
}
