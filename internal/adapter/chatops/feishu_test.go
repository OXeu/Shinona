package chatops

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/run"
)

const feishuMessage = `{"schema":"2.0","header":{"event_type":"im.message.receive_v1","token":"signing-secret"},"event":` +
	`{"sender":{"sender_type":"user","sender_id":{"open_id":"ou_user","user_id":"user"}},"message":` +
	`{"chat_id":"oc_chat","chat_type":"p2p","message_id":"om_message","message_type":"text","content":"{\"text\":\"hello Feishu\"}"}}}`

func TestFeishuWebhook(t *testing.T) {
	s, runner := newTestService(t)
	replies := make(chan map[string]string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		decodeProviderRequest(t, r, &payload)
		if r.Method != http.MethodPost {
			t.Errorf("unexpected Feishu method %s", r.Method)
		}
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			if payload["app_id"] != "cli_app" || payload["app_secret"] != testBot {
				t.Error("unexpected Feishu token request")
			}
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"tenant-token"}`)
		case "/open-apis/im/v1/messages/om_message/reply":
			checkFeishuReply(t, r, payload, runner.output)
			replies <- payload
			_, _ = io.WriteString(w, `{"code":0}`)
		case "/open-apis/im/v1/messages":
			checkFeishuReply(t, r, payload, runner.output)
			if r.URL.Query().Get("receive_id_type") != "chat_id" || payload["receive_id"] != "oc_chat" {
				t.Error("Feishu fallback delivery did not target the chat")
			}
			replies <- payload
			_, _ = io.WriteString(w, `{"code":0}`)
		default:
			t.Errorf("unexpected Feishu path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.FeishuBaseURL = server.URL
	out := createTestChannel(t, s, CreateInput{Provider: feishu, AppID: "cli_app", AllowedUsers: []string{"ou_user"}})
	router := testRoutes(s)
	challenge := `{"type":"url_verification","token":"signing-secret","challenge":"feishu-challenge"}`
	postCallback(t, router, out.CallbackURL, strings.Replace(challenge, testSecret, "incorrect", 1), nil, http.StatusUnauthorized)
	response := postCallback(t, router, out.CallbackURL, challenge, nil, http.StatusOK)
	assertChallenge(t, response, "feishu-challenge")

	missingToken := strings.Replace(feishuMessage, `,"token":"signing-secret"`, "", 1)
	postCallback(t, router, out.CallbackURL, missingToken, nil, http.StatusUnauthorized)
	postCallback(t, router, out.CallbackURL, feishuMessage+" ", feishuHeaders(feishuMessage), http.StatusUnauthorized)
	assertNoSubmission(t, runner)

	postCallback(t, router, out.CallbackURL, feishuMessage, nil, http.StatusOK)
	assertSubmission(t, runner, feishu, "hello Feishu", run.ReadOnly)
	close(runner.finished)
	receive(t, replies)

	messageNoID := strings.Replace(missingToken, `"message_id":"om_message",`, "", 1)
	encrypted := encryptFeishuForTest(t, messageNoID)
	postCallback(t, router, out.CallbackURL, encrypted, nil, http.StatusUnauthorized)
	postCallback(t, router, out.CallbackURL, encrypted, feishuHeaders(encrypted), http.StatusOK)
	assertSubmission(t, runner, feishu, "hello Feishu", run.ReadOnly)
	receive(t, replies)
}

func checkFeishuReply(t *testing.T, r *http.Request, payload map[string]string, text string) {
	t.Helper()
	var content map[string]string
	err := json.Unmarshal([]byte(payload["content"]), &content)
	if err != nil || content["text"] != text || payload["msg_type"] != "text" ||
		r.Header.Get("Authorization") != "Bearer tenant-token" {
		t.Errorf("unexpected Feishu reply %+v, error %v", payload, err)
	}
}

func feishuHeaders(body string) http.Header {
	const timestamp, nonce = "1750000000", "test-nonce"
	hash := sha256.Sum256([]byte(timestamp + nonce + testSecret + body))
	headers := make(http.Header)
	headers.Set("X-Lark-Request-Timestamp", timestamp)
	headers.Set("X-Lark-Request-Nonce", nonce)
	headers.Set("X-Lark-Signature", hex.EncodeToString(hash[:]))
	return headers
}

func encryptFeishuForTest(t *testing.T, body string) string {
	t.Helper()
	key := sha256.Sum256([]byte(testSecret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	iv := []byte("1234567890123456")
	pad := aes.BlockSize - len(body)%aes.BlockSize
	data := append([]byte(body), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(data, data)
	payload := base64.StdEncoding.EncodeToString(append(iv, data...))
	return `{"encrypt":"` + payload + `"}`
}
