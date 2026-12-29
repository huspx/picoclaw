package slack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	slacksdk "github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

func TestParseSlackChatID(t *testing.T) {
	tests := []struct {
		name       string
		chatID     string
		wantChanID string
		wantThread string
	}{
		{
			name:       "channel only",
			chatID:     "C123456",
			wantChanID: "C123456",
			wantThread: "",
		},
		{
			name:       "channel with thread",
			chatID:     "C123456/1234567890.123456",
			wantChanID: "C123456",
			wantThread: "1234567890.123456",
		},
		{
			name:       "DM channel",
			chatID:     "D987654",
			wantChanID: "D987654",
			wantThread: "",
		},
		{
			name:       "empty string",
			chatID:     "",
			wantChanID: "",
			wantThread: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chanID, threadTS := parseSlackChatID(tt.chatID)
			if chanID != tt.wantChanID {
				t.Errorf("parseSlackChatID(%q) channelID = %q, want %q", tt.chatID, chanID, tt.wantChanID)
			}
			if threadTS != tt.wantThread {
				t.Errorf("parseSlackChatID(%q) threadTS = %q, want %q", tt.chatID, threadTS, tt.wantThread)
			}
		})
	}
}

func TestResolveSlackOutboundTarget_PrefersContextTopicID(t *testing.T) {
	deliveryChatID, channelID, threadTS := resolveSlackOutboundTarget("C123456", &bus.InboundContext{
		Channel: "slack",
		ChatID:  "C123456",
		TopicID: "1234567890.123456",
	})

	if deliveryChatID != "C123456/1234567890.123456" {
		t.Fatalf("deliveryChatID = %q, want %q", deliveryChatID, "C123456/1234567890.123456")
	}
	if channelID != "C123456" {
		t.Fatalf("channelID = %q, want %q", channelID, "C123456")
	}
	if threadTS != "1234567890.123456" {
		t.Fatalf("threadTS = %q, want %q", threadTS, "1234567890.123456")
	}
}

func TestStripBotMention(t *testing.T) {
	ch := &SlackChannel{botUserID: "U12345BOT"}

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "mention at start",
			input: "<@U12345BOT> hello there",
			want:  "hello there",
		},
		{
			name:  "mention in middle",
			input: "hey <@U12345BOT> can you help",
			want:  "hey  can you help",
		},
		{
			name:  "no mention",
			input: "hello world",
			want:  "hello world",
		},
		{
			name:  "empty string",
			input: "",
			want:  "",
		},
		{
			name:  "only mention",
			input: "<@U12345BOT>",
			want:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ch.stripBotMention(tt.input)
			if got != tt.want {
				t.Errorf("stripBotMention(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestNewSlackChannel(t *testing.T) {
	msgBus := bus.NewMessageBus()
	bc := &config.Channel{Type: "slack", Enabled: true}

	t.Run("missing bot token", func(t *testing.T) {
		cfg := &config.SlackSettings{}
		cfg.AppToken = *config.NewSecureString("xapp-test")
		_, err := NewSlackChannel(bc, cfg, msgBus)
		if err == nil {
			t.Error("expected error for missing bot_token, got nil")
		}
	})

	t.Run("missing app token", func(t *testing.T) {
		cfg := &config.SlackSettings{}
		cfg.BotToken = *config.NewSecureString("xoxb-test")
		_, err := NewSlackChannel(bc, cfg, msgBus)
		if err == nil {
			t.Error("expected error for missing app_token, got nil")
		}
	})

	t.Run("valid config", func(t *testing.T) {
		cfg := &config.SlackSettings{}
		cfg.BotToken = *config.NewSecureString("xoxb-test")
		cfg.AppToken = *config.NewSecureString("xapp-test")
		bc := &config.Channel{Type: "slack", Enabled: true, AllowFrom: []string{"U123"}}
		ch, err := NewSlackChannel(bc, cfg, msgBus)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ch.Name() != "slack" {
			t.Errorf("Name() = %q, want %q", ch.Name(), "slack")
		}
		if ch.IsRunning() {
			t.Error("new channel should not be running")
		}
	})
}

func TestSlackChannelIsAllowed(t *testing.T) {
	msgBus := bus.NewMessageBus()

	t.Run("empty allowlist allows all", func(t *testing.T) {
		bc := &config.Channel{Type: config.ChannelSlack, Enabled: true, AllowFrom: []string{}}
		cfg := &config.SlackSettings{}
		cfg.BotToken = *config.NewSecureString("xoxb-test")
		cfg.AppToken = *config.NewSecureString("xapp-test")
		ch, _ := NewSlackChannel(bc, cfg, msgBus)
		if !ch.IsAllowed("U_ANYONE") {
			t.Error("empty allowlist should allow all users")
		}
	})

	t.Run("allowlist restricts users", func(t *testing.T) {
		bc := &config.Channel{Type: config.ChannelSlack, Enabled: true, AllowFrom: []string{"U_ALLOWED"}}
		cfg := &config.SlackSettings{}
		cfg.BotToken = *config.NewSecureString("xoxb-test")
		cfg.AppToken = *config.NewSecureString("xapp-test")
		ch, _ := NewSlackChannel(bc, cfg, msgBus)
		if !ch.IsAllowed("U_ALLOWED") {
			t.Error("allowed user should pass allowlist check")
		}
		if ch.IsAllowed("U_BLOCKED") {
			t.Error("non-allowed user should be blocked")
		}
	})
}

func TestSendMedia_SendsCaptionFallbackAfterUploads(t *testing.T) {
	ch := &SlackChannel{
		BaseChannel: channels.NewBaseChannel("slack", nil, nil, nil),
	}
	ch.SetRunning(true)

	store := media.NewFileMediaStore()
	ch.SetMediaStore(store)

	tmpDir := t.TempDir()
	localPath := filepath.Join(tmpDir, "report.txt")
	if err := os.WriteFile(localPath, []byte("attachment body"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	ref, err := store.Store(localPath, media.MediaMeta{
		Filename:    "report.txt",
		ContentType: "text/plain",
	}, "test-scope")
	if err != nil {
		t.Fatalf("Store() error = %v", err)
	}

	var uploaded []slackUploadRecord
	var posted []string
	ch.uploadFileFn = func(ctx context.Context, params slacksdk.UploadFileParameters) error {
		uploaded = append(uploaded, slackUploadRecord{
			Channel: params.Channel,
			Thread:  params.ThreadTimestamp,
			File:    params.File,
			Name:    params.Filename,
			Title:   params.Title,
		})
		return nil
	}
	ch.postTextFn = func(ctx context.Context, channelID, threadTS, text string) error {
		posted = append(posted, channelID+"|"+threadTS+"|"+text)
		return nil
	}

	_, err = ch.SendMedia(context.Background(), bus.OutboundMediaMessage{
		ChatID: "C123456/1234567890.123456",
		Parts: []bus.MediaPart{{
			Ref:         ref,
			Type:        "file",
			Filename:    "report.txt",
			ContentType: "text/plain",
			Caption:     "shared caption",
		}},
	})
	if err != nil {
		t.Fatalf("SendMedia() error = %v", err)
	}
	if len(uploaded) != 1 {
		t.Fatalf("uploads = %v, want 1 upload", uploaded)
	}
	if uploaded[0].Title != "shared caption" {
		t.Fatalf("upload title = %q, want shared caption", uploaded[0].Title)
	}
	if len(posted) != 1 || posted[0] != "C123456|1234567890.123456|shared caption" {
		t.Fatalf("posted = %v, want fallback text in same thread", posted)
	}
}

type slackUploadRecord struct {
	Channel string
	Thread  string
	File    string
	Name    string
	Title   string
}

func TestSlackHistoryContent(t *testing.T) {
	tests := []struct {
		name    string
		content string
		ev      *slackevents.MessageEvent
		want    string
	}{
		{
			name:    "text only",
			content: "hello channel",
			want:    "hello channel",
		},
		{
			name: "file only uses placeholder",
			ev: &slackevents.MessageEvent{
				Message: &slacksdk.Msg{
					Files: []slacksdk.File{{Name: "notes.pdf"}},
				},
			},
			want: "[file: notes.pdf]",
		},
		{
			name:    "text and multiple files",
			content: "see attached",
			ev: &slackevents.MessageEvent{
				Message: &slacksdk.Msg{
					Files: []slacksdk.File{
						{Name: "a.png"},
						{Name: ""},
					},
				},
			},
			want: "see attached\n[file: a.png]\n[file: file]",
		},
		{
			name:    "empty",
			content: "   ",
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := slackHistoryContent(tt.content, tt.ev); got != tt.want {
				t.Fatalf("slackHistoryContent() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSlackBuildInboundContext_ThreadUsesChannelID(t *testing.T) {
	ch := &SlackChannel{
		BaseChannel: channels.NewBaseChannel("slack", nil, nil, nil),
		teamID:      "T123",
	}
	got := ch.buildInboundContext("C123456", "1234567890.123456", "1234567890.999999", "U456", "channel")
	if got.ChatID != "C123456" {
		t.Fatalf("ChatID = %q, want %q without threadTS", got.ChatID, "C123456")
	}
	if got.TopicID != "1234567890.123456" {
		t.Fatalf("TopicID = %q, want %q", got.TopicID, "1234567890.123456")
	}
	if got.ChatType != "channel" {
		t.Fatalf("ChatType = %q, want %q", got.ChatType, "channel")
	}
	if got.Raw["thread_ts"] != "1234567890.123456" {
		t.Fatalf("Raw[thread_ts] = %q, want %q", got.Raw["thread_ts"], "1234567890.123456")
	}
}

func newSlackReplyTestChannel(api *slacksdk.Client) (*SlackChannel, *bus.MessageBus, media.MediaStore) {
	msgBus := bus.NewMessageBus()
	cfg := &config.SlackSettings{
		BotToken: *config.NewSecureString("xoxb-secret"),
	}
	store := media.NewFileMediaStore()
	ch := &SlackChannel{
		BaseChannel: channels.NewBaseChannel("slack", cfg, msgBus, nil),
		config:      cfg,
		api:         api,
		botUserID:   "UBOT",
		teamID:      "T123",
		ctx:         context.Background(),
	}
	ch.SetMediaStore(store)
	return ch, msgBus, store
}

func mustReceiveSlackInbound(t *testing.T, msgBus *bus.MessageBus) bus.InboundMessage {
	t.Helper()
	select {
	case msg := <-msgBus.InboundChan():
		return msg
	case <-time.After(time.Second):
		t.Fatal("expected slack inbound message")
		return bus.InboundMessage{}
	}
}

func TestHandleMessageEvent_ReplyReferenceTextAndCache(t *testing.T) {
	var historyCalls atomic.Int32
	api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/conversations.history") {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		historyCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"messages": []map[string]any{
				{
					"type":     "message",
					"ts":       "1700000000.000100",
					"user":     "U_ROOT",
					"username": "Alice",
					"text":     "original thread root",
				},
			},
		})
	})

	ch, msgBus, _ := newSlackReplyTestChannel(api)

	ev1 := &slackevents.MessageEvent{
		Channel:         "C123",
		User:            "U_REPLY",
		Text:            "reply one",
		TimeStamp:       "1700000000.000200",
		ThreadTimeStamp: "1700000000.000100",
	}
	ch.handleMessageEvent(ev1)
	msg1 := mustReceiveSlackInbound(t, msgBus)
	if msg1.Context.ReplyToMessageID != "1700000000.000100" {
		t.Fatalf("ReplyToMessageID = %q, want 1700000000.000100", msg1.Context.ReplyToMessageID)
	}
	ref := msg1.Context.ReplyReference
	if ref == nil {
		t.Fatal("expected ReplyReference")
	}
	if ref.AuthorID != "U_ROOT" || ref.AuthorName != "Alice" || ref.Content != "original thread root" {
		t.Fatalf("unexpected ReplyReference: %+v", ref)
	}
	if ref.UnavailableReason != "" {
		t.Fatalf("unexpected UnavailableReason: %q", ref.UnavailableReason)
	}

	// Second reply in same thread hits the 30s cache.
	ev2 := &slackevents.MessageEvent{
		Channel:         "C123",
		User:            "U_REPLY",
		Text:            "reply two",
		TimeStamp:       "1700000000.000300",
		ThreadTimeStamp: "1700000000.000100",
	}
	ch.handleMessageEvent(ev2)
	msg2 := mustReceiveSlackInbound(t, msgBus)
	if msg2.Context.ReplyReference == nil || msg2.Context.ReplyReference.Content != "original thread root" {
		t.Fatalf("expected cached ReplyReference, got %+v", msg2.Context.ReplyReference)
	}
	if got := historyCalls.Load(); got != 1 {
		t.Fatalf("conversations.history calls = %d, want 1", got)
	}
}

func TestHandleMessageEvent_ReplyReferenceDownloadsImageAndSummarizesFiles(t *testing.T) {
	var authHeader string
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("fake-slack-image-bytes"))
	}))
	t.Cleanup(fileSrv.Close)
	fileURL, err := url.Parse(fileSrv.URL)
	if err != nil {
		t.Fatalf("parse fileSrv URL: %v", err)
	}

	api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"messages": []map[string]any{
				{
					"type": "message",
					"ts":   "1700000001.000100",
					"bot_profile": map[string]any{
						"app_id": "A_BOT",
						"name":   "ReleaseBot",
					},
					"files": []map[string]any{
						{
							"id":                   "F_IMG",
							"name":                 "shot.png",
							"mimetype":             "image/png",
							"filetype":             "png",
							"url_private_download": fileSrv.URL + "/shot.png",
						},
						{
							"id":       "F_PDF",
							"name":     "spec.pdf",
							"mimetype": "application/pdf",
							"filetype": "pdf",
						},
						{
							"id":       "F_AUD",
							"name":     "clip.mp3",
							"mimetype": "audio/mpeg",
						},
						{
							"id":       "F_VID",
							"name":     "demo.mp4",
							"mimetype": "video/mp4",
						},
					},
				},
			},
		})
	})

	ch, msgBus, store := newSlackReplyTestChannel(api)
	ch.replyHTTPClient = fileSrv.Client()
	ch.replyHostAllow = func(host string) bool {
		return strings.EqualFold(host, fileURL.Hostname())
	}

	// Empty text should still trigger when replyReference is present.
	ch.handleMessageEvent(&slackevents.MessageEvent{
		Channel:         "C123",
		User:            "U_REPLY",
		Text:            "",
		TimeStamp:       "1700000001.000200",
		ThreadTimeStamp: "1700000001.000100",
	})

	inbound := mustReceiveSlackInbound(t, msgBus)
	ref := inbound.Context.ReplyReference
	if ref == nil {
		t.Fatal("expected ReplyReference")
	}
	if ref.AuthorID != "A_BOT" || ref.AuthorName != "ReleaseBot" {
		t.Fatalf("unexpected bot author: id=%q name=%q", ref.AuthorID, ref.AuthorName)
	}
	if authHeader != "Bearer xoxb-secret" {
		t.Fatalf("Authorization = %q, want Bearer xoxb-secret", authHeader)
	}
	if len(ref.Images) != 1 || !strings.HasPrefix(ref.Images[0], "media://") {
		t.Fatalf("Images = %v, want 1 media:// ref", ref.Images)
	}
	resolved, err := store.Resolve(ref.Images[0])
	if err != nil {
		t.Fatalf("store.Resolve() error = %v", err)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		t.Fatalf("os.ReadFile() error = %v", err)
	}
	if string(data) != "fake-slack-image-bytes" {
		t.Fatalf("stored image content = %q, want fake-slack-image-bytes", string(data))
	}
	if len(ref.Attachments) != 3 {
		t.Fatalf("Attachments = %+v, want 3 summaries", ref.Attachments)
	}
	if ref.Attachments[0].Kind != "file" || ref.Attachments[0].Name != "spec.pdf" ||
		ref.Attachments[1].Kind != "audio" || ref.Attachments[1].Name != "clip.mp3" ||
		ref.Attachments[2].Kind != "video" || ref.Attachments[2].Name != "demo.mp4" {
		t.Fatalf("unexpected Attachments: %+v", ref.Attachments)
	}
}

func TestHandleMessageEvent_ReplyImageBlocksNonSlackHostAndRedirect(t *testing.T) {
	t.Run("non-slack initial host never receives bearer token", func(t *testing.T) {
		var thirdPartyHits atomic.Int32
		thirdParty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			thirdPartyHits.Add(1)
			_, _ = w.Write([]byte("stolen"))
		}))
		t.Cleanup(thirdParty.Close)

		api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"messages": []map[string]any{
					{
						"type": "message",
						"ts":   "1700000002.000100",
						"user": "U_ROOT",
						"files": []map[string]any{
							{
								"id":                   "F_EVIL",
								"name":                 "evil.png",
								"mimetype":             "image/png",
								"url_private_download": thirdParty.URL + "/evil.png",
							},
						},
					},
				},
			})
		})

		ch, msgBus, _ := newSlackReplyTestChannel(api)
		ch.replyHTTPClient = thirdParty.Client()
		// Keep default isAllowedSlackFileHost (replyHostAllow == nil).
		ch.handleMessageEvent(&slackevents.MessageEvent{
			Channel:         "C123",
			User:            "U_REPLY",
			Text:            "check image",
			TimeStamp:       "1700000002.000200",
			ThreadTimeStamp: "1700000002.000100",
		})

		msg := mustReceiveSlackInbound(t, msgBus)
		if thirdPartyHits.Load() != 0 {
			t.Fatalf("thirdParty received %d requests, want 0", thirdPartyHits.Load())
		}
		if msg.Context.ReplyReference == nil || len(msg.Context.ReplyReference.Images) != 0 {
			t.Fatalf("expected no downloaded image, got %+v", msg.Context.ReplyReference)
		}
		if msg.Context.ReplyReference.UnavailableReason != "not-delivered" {
			t.Fatalf("UnavailableReason = %q, want not-delivered", msg.Context.ReplyReference.UnavailableReason)
		}
	})

	t.Run("redirect to third-party host is blocked without sending request", func(t *testing.T) {
		var thirdPartyHits atomic.Int32
		redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://third-party.invalid/steal.png", http.StatusFound)
		}))
		t.Cleanup(redirectSrv.Close)
		allowedURL, err := url.Parse(redirectSrv.URL)
		if err != nil {
			t.Fatalf("parse redirectSrv URL: %v", err)
		}

		api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"messages": []map[string]any{
					{
						"type": "message",
						"ts":   "1700000003.000100",
						"user": "U_ROOT",
						"files": []map[string]any{
							{
								"id":                   "F_REDIR",
								"name":                 "redir.png",
								"mimetype":             "image/png",
								"url_private_download": redirectSrv.URL + "/redir.png",
							},
						},
					},
				},
			})
		})

		ch, msgBus, _ := newSlackReplyTestChannel(api)
		baseTransport := redirectSrv.Client().Transport
		if baseTransport == nil {
			baseTransport = http.DefaultTransport
		}
		ch.replyHTTPClient = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.EqualFold(req.URL.Hostname(), "third-party.invalid") {
					thirdPartyHits.Add(1)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       http.NoBody,
						Header:     make(http.Header),
						Request:    req,
					}, nil
				}
				return baseTransport.RoundTrip(req)
			}),
		}
		ch.replyHostAllow = func(host string) bool {
			return strings.EqualFold(host, allowedURL.Hostname())
		}
		ch.handleMessageEvent(&slackevents.MessageEvent{
			Channel:         "C123",
			User:            "U_REPLY",
			Text:            "check redirect",
			TimeStamp:       "1700000003.000200",
			ThreadTimeStamp: "1700000003.000100",
		})

		msg := mustReceiveSlackInbound(t, msgBus)
		if thirdPartyHits.Load() != 0 {
			t.Fatalf("thirdParty received %d redirected requests, want 0", thirdPartyHits.Load())
		}
		if msg.Context.ReplyReference == nil || len(msg.Context.ReplyReference.Images) != 0 {
			t.Fatalf("expected no downloaded image, got %+v", msg.Context.ReplyReference)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestHandleMessageEvent_ReplyReferenceErrorAndTombstoneAndMismatch(t *testing.T) {
	tests := []struct {
		name       string
		response   map[string]any
		wantReason string
	}{
		{
			name:       "missing_scope maps to permission-denied",
			response:   map[string]any{"ok": false, "error": "missing_scope"},
			wantReason: "permission-denied",
		},
		{
			name: "tombstone maps to deleted",
			response: map[string]any{
				"ok": true,
				"messages": []map[string]any{
					{"type": "message", "subtype": "tombstone", "ts": "1700000004.000100"},
				},
			},
			wantReason: "deleted",
		},
		{
			name: "timestamp mismatch drops message as not-found",
			response: map[string]any{
				"ok": true,
				"messages": []map[string]any{
					{"type": "message", "ts": "1700000004.999999", "text": "wrong message"},
				},
			},
			wantReason: "not-found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(tt.response)
			})
			ch, msgBus, _ := newSlackReplyTestChannel(api)
			ch.handleMessageEvent(&slackevents.MessageEvent{
				Channel:         "C123",
				User:            "U_REPLY",
				Text:            "follow up",
				TimeStamp:       "1700000004.000200",
				ThreadTimeStamp: "1700000004.000100",
			})
			msg := mustReceiveSlackInbound(t, msgBus)
			if msg.Context.ReplyReference == nil {
				t.Fatal("expected ReplyReference")
			}
			if msg.Context.ReplyReference.UnavailableReason != tt.wantReason {
				t.Fatalf("UnavailableReason = %q, want %q", msg.Context.ReplyReference.UnavailableReason, tt.wantReason)
			}
			if msg.Context.ReplyReference.Content != "" {
				t.Fatalf("Content = %q, want empty", msg.Context.ReplyReference.Content)
			}
		})
	}
}

func TestHandleAppMention_IncludesReplyReferenceAndAllowsMentionOnly(t *testing.T) {
	api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"messages": []map[string]any{
				{
					"type": "message",
					"ts":   "1700000005.000100",
					"user": "U_ROOT",
					"text": "mentioned root",
				},
			},
		})
	})

	ch, msgBus, _ := newSlackReplyTestChannel(api)
	ch.handleAppMention(&slackevents.AppMentionEvent{
		Channel:         "C123",
		User:            "U_CALLER",
		Text:            "<@UBOT>",
		TimeStamp:       "1700000005.000200",
		ThreadTimeStamp: "1700000005.000100",
	})

	msg := mustReceiveSlackInbound(t, msgBus)
	if msg.Context.ReplyToMessageID != "1700000005.000100" {
		t.Fatalf("ReplyToMessageID = %q, want 1700000005.000100", msg.Context.ReplyToMessageID)
	}
	if msg.Context.ReplyReference == nil || msg.Context.ReplyReference.Content != "mentioned root" {
		t.Fatalf("unexpected ReplyReference: %+v", msg.Context.ReplyReference)
	}
}
