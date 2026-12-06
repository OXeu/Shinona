package chatops

import (
	"bytes"
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	telegramBaseURL = "https://api.telegram.org"
	feishuBaseURL   = "https://open.feishu.cn"
	slackBaseURL    = "https://slack.com"
)

func (s *Service) reply(ctx context.Context, ch pinagent.ChatOpsChannel, msg InboundMessage, text string) error {
	switch ch.Provider {
	case telegram:
		return s.replyTelegram(ctx, ch, msg, text)
	case feishu:
		return s.replyFeishu(ctx, ch, msg, text)
	case slack:
		return s.replySlack(ctx, ch, msg, text)
	default:
		return pinagent.ErrInvalid
	}
}

func (s *Service) telegramEndpoint(ch pinagent.ChatOpsChannel, method string) string {
	base := strings.TrimRight(cmp.Or(s.TelegramBaseURL, telegramBaseURL), "/")
	return base + "/bot" + url.PathEscape(ch.BotToken) + "/" + method
}

type telegramReply struct {
	ChatID           string                   `json:"chat_id"`
	Text             string                   `json:"text"`
	ReplyToMessageID int64                    `json:"reply_to_message_id,omitzero"`
	ReplyParameters  *telegramReplyParameters `json:"reply_parameters,omitzero"`
}

type telegramReplyParameters struct {
	MessageID int64 `json:"message_id"`
}

func (s *Service) replyTelegram(ctx context.Context, ch pinagent.ChatOpsChannel, msg InboundMessage, text string) error {
	payload := telegramReply{ChatID: msg.ChatID}
	if id, err := strconv.ParseInt(msg.MessageID, 10, 64); err == nil && id > 0 {
		payload.ReplyToMessageID = id
		payload.ReplyParameters = &telegramReplyParameters{MessageID: id}
	}
	endpoint := s.telegramEndpoint(ch, "sendMessage")
	for chunk := range telegramChunks(text) {
		payload.Text = chunk
		var result botAPIResult
		if err := s.postJSON(ctx, ch.OwnerID, endpoint, "", payload, &result); err != nil {
			return err
		}
		if !result.OK {
			return errors.New("sendMessage was rejected by Telegram")
		}
	}
	return nil
}

// telegramChunks splits on rune boundaries and omits whitespace-only chunks.
func telegramChunks(text string) func(func(string) bool) {
	const limit = 4096
	return func(yield func(string) bool) {
		start, count := 0, 0
		for i := range text {
			if count == limit {
				if part := strings.TrimSpace(text[start:i]); part != "" && !yield(part) {
					return
				}
				start, count = i, 0
			}
			count++
		}
		if part := strings.TrimSpace(text[start:]); part != "" {
			yield(part)
		}
	}
}

type feishuResult struct {
	Code              int    `json:"code"`
	TenantAccessToken string `json:"tenant_access_token"`
}

func (s *Service) replyFeishu(ctx context.Context, ch pinagent.ChatOpsChannel, msg InboundMessage, text string) error {
	base := strings.TrimRight(cmp.Or(s.FeishuBaseURL, feishuBaseURL), "/")
	credentials := map[string]string{"app_id": ch.AppID, "app_secret": ch.BotToken}
	var auth feishuResult
	if err := s.postJSON(ctx, ch.OwnerID, base+"/open-apis/auth/v3/tenant_access_token/internal", "", credentials, &auth); err != nil {
		return err
	}
	if auth.Code != 0 || auth.TenantAccessToken == "" {
		return fmt.Errorf("tenant token request was rejected by Feishu (code %d)", auth.Code)
	}

	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return errors.New("encode Feishu reply text")
	}
	payload := map[string]string{"msg_type": "text", "content": string(content)}
	endpoint := base + "/open-apis/im/v1/messages"
	if msg.MessageID == "" {
		endpoint += "?receive_id_type=chat_id"
		payload["receive_id"] = msg.ChatID
	} else {
		endpoint += "/" + url.PathEscape(msg.MessageID) + "/reply"
	}
	var result feishuResult
	if err := s.postJSON(ctx, ch.OwnerID, endpoint, auth.TenantAccessToken, payload, &result); err != nil {
		return err
	}
	if result.Code != 0 {
		return fmt.Errorf("message delivery was rejected by Feishu (code %d)", result.Code)
	}
	return nil
}

func (s *Service) replySlack(ctx context.Context, ch pinagent.ChatOpsChannel, msg InboundMessage, text string) error {
	payload := struct {
		Channel  string `json:"channel"`
		Text     string `json:"text"`
		ThreadTS string `json:"thread_ts,omitempty"`
	}{
		Channel: msg.ChatID, Text: text, ThreadTS: msg.MessageID,
	}
	base := strings.TrimRight(cmp.Or(s.SlackBaseURL, slackBaseURL), "/")
	var result botAPIResult
	if err := s.postJSON(ctx, ch.OwnerID, base+"/api/chat.postMessage", ch.BotToken, payload, &result); err != nil {
		return err
	}
	if !result.OK {
		return errors.New("chat.postMessage was rejected by Slack")
	}
	return nil
}

type botAPIResult struct {
	OK bool `json:"ok"`
}

func (s *Service) postJSON(ctx context.Context, owner, endpoint, bearer string, payload, result any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("encode ChatOps API request")
	}
	return s.requestJSON(ctx, owner, http.MethodPost, endpoint, bearer, bytes.NewReader(body), result)
}
