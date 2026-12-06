package chatops

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/OXeu/shinona/internal/run"
)

func TestTelegramLongPoll(t *testing.T) {
	s, runner := newTestService(t)
	s.EnableLongPoll = true
	s.AllowPrivateEndpoints = false
	s.AllowPrivateForOwner = func(_ context.Context, owner string) bool { return owner == testOwner }
	offsets := make(chan string, 5)
	replies := make(chan telegramReply, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bot" + testBot + "/getUpdates":
			offset := r.URL.Query().Get("offset")
			if r.Method != http.MethodGet || r.URL.Query().Get("timeout") != "10" {
				t.Error("unexpected Telegram polling request")
			}
			select {
			case offsets <- offset:
			default:
			}
			if offset == "1" {
				accepted := telegramBody(10, 7, -9, "group", "polled message", false)
				denied := telegramBody(11, 6, -9, "group", "denied", false)
				bot := telegramBody(12, 7, -9, "group", "bot", true)
				_, _ = fmt.Fprintf(w, `{"ok":true,"result":[%s,%s,%s,%s]}`, bot, accepted, denied, accepted)
			} else {
				_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
			}
		case "/bot" + testBot + "/sendMessage":
			var payload telegramReply
			decodeProviderRequest(t, r, &payload)
			replies <- payload
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			t.Errorf("unexpected request %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.TelegramBaseURL = server.URL
	out := createTestChannel(t, s, CreateInput{
		Provider: telegram, TransportMode: longPoll, AllowedUsers: []string{"7"}, AllowedChats: []string{"-9"},
	})
	router := testRoutes(s)
	postCallback(t, router, out.CallbackURL, telegramBody(1, 7, -9, "group", "webhook", false), nil, http.StatusOK)
	assertNoSubmission(t, runner)

	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s.Serve(ctx)
	}()
	defer func() {
		cancel()
		receive(t, stopped)
	}()

	if offset := receive(t, offsets); offset != "1" {
		t.Fatalf("first offset was %q", offset)
	}
	assertSubmission(t, runner, telegram, "polled message", run.ReadOnly)
	close(runner.finished)
	if reply := receive(t, replies); reply.ChatID != "-9" || reply.Text != runner.output || reply.ReplyToMessageID != 17 {
		t.Fatalf("unexpected Telegram poll reply %+v", reply)
	}
	if offset := receive(t, offsets); offset != "13" {
		t.Fatalf("second offset was %q", offset)
	}
	saved, err := s.Get(t.Context(), testOwner, testAgent, out.Channel.ID)
	if err != nil || saved.PollOffset != 12 {
		t.Fatalf("saved offset is %d, error %v", saved.PollOffset, err)
	}
	assertNoSubmission(t, runner)
}

func TestPollUsesCurrentChannelPolicy(t *testing.T) {
	s, runner := newTestService(t)
	polling, updated := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot"+testBot+"/getUpdates" {
			t.Errorf("unexpected provider request %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		close(polling)
		select {
		case <-updated:
			message := telegramBody(20, 7, 42, "private", "now blocked", false)
			_, _ = fmt.Fprintf(w, `{"ok":true,"result":[%s]}`, message)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	s.TelegramBaseURL = server.URL
	out := createTestChannel(t, s, CreateInput{Provider: telegram, TransportMode: longPoll, AllowedUsers: []string{"7"}})
	errs := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { errs <- s.pollTelegram(ctx, out.Channel) }()
	receive(t, polling)
	updatedCh, err := s.Update(ctx, testOwner, testAgent, out.Channel.ID, UpdateInput{AllowedUsers: new([]string{"8"})})
	if err != nil {
		t.Fatal(err)
	}
	close(updated)
	if err := receive(t, errs); err != nil {
		t.Fatal(err)
	}
	saved, err := s.Get(ctx, testOwner, testAgent, out.Channel.ID)
	if err != nil || saved.PollOffset != 20 || !slices.Equal(saved.AllowedUsers, updatedCh.AllowedUsers) {
		t.Fatalf("polling offset overwrote the new policy: %+v, %v", saved, err)
	}
	assertNoSubmission(t, runner)
}

func TestServeWithoutLongPollNeedsNoDependencies(t *testing.T) {
	s := &Service{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s.Serve(ctx)
	}()
	select {
	case <-stopped:
		t.Fatal("Serve returned before shutdown")
	default:
	}
	cancel()
	receive(t, stopped)
	s.Wait()
}
