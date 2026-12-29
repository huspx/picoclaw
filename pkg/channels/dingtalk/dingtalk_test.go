package dingtalk

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/grouphistory"
	"github.com/sipeed/picoclaw/pkg/media"
)

func newTestDingTalkChannel(
	t *testing.T,
	cfg config.DingTalkSettings,
	bc *config.Channel,
) (*DingTalkChannel, *bus.MessageBus) {
	t.Helper()

	if cfg.ClientID == "" {
		cfg.ClientID = "test-client-id"
	}
	if cfg.ClientSecret.String() == "" {
		cfg.ClientSecret.Set("test-client-secret")
	}

	msgBus := bus.NewMessageBus()
	if bc == nil {
		bc = &config.Channel{Type: config.ChannelDingTalk, Enabled: true}
	}
	ch, err := NewDingTalkChannel(bc, &cfg, msgBus)
	if err != nil {
		t.Fatalf("new channel: %v", err)
	}
	return ch, msgBus
}

func mustReceiveInbound(t *testing.T, msgBus *bus.MessageBus) bus.InboundMessage {
	t.Helper()
	select {
	case msg := <-msgBus.InboundChan():
		return msg
	case <-time.After(time.Second):
		t.Fatal("expected inbound message")
		return bus.InboundMessage{}
	}
}

func TestOnChatBotMessageReceived_GroupMentionOnlyUsesIsInAtListAndStripsMention(t *testing.T) {
	bc := &config.Channel{
		Type:         config.ChannelDingTalk,
		Enabled:      true,
		GroupTrigger: config.GroupTriggerConfig{MentionOnly: true},
	}
	ch, msgBus := newTestDingTalkChannel(t, config.DingTalkSettings{}, bc)

	_, err := ch.onChatBotMessageReceived(context.Background(), &chatbot.BotCallbackDataModel{
		Text:             chatbot.BotCallbackDataTextModel{Content: "  @bot /help  "},
		SenderStaffId:    "staff-123",
		SenderNick:       "Alice",
		ConversationType: "2",
		ConversationId:   "group-abc",
		SessionWebhook:   "https://example.com/webhook",
		IsInAtList:       true,
	})
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}

	inbound := mustReceiveInbound(t, msgBus)
	if inbound.Channel != "dingtalk" {
		t.Fatalf("channel=%q", inbound.Channel)
	}
	if inbound.ChatID != "group-abc" {
		t.Fatalf("chat_id=%q", inbound.ChatID)
	}
	if inbound.Context.ChatType != "group" {
		t.Fatalf("chat_type=%q", inbound.Context.ChatType)
	}
	if inbound.Content != "/help" {
		t.Fatalf("content=%q", inbound.Content)
	}
}

func TestOnChatBotMessageReceived_DirectFallbackSenderIDUsesConversationID(t *testing.T) {
	ch, msgBus := newTestDingTalkChannel(t, config.DingTalkSettings{}, nil)

	_, err := ch.onChatBotMessageReceived(context.Background(), &chatbot.BotCallbackDataModel{
		Text:             chatbot.BotCallbackDataTextModel{Content: "ping"},
		SenderStaffId:    "",
		SenderId:         "openid-user-42",
		SenderNick:       "Bob",
		ConversationType: "1",
		ConversationId:   "conv-direct-42",
		SessionWebhook:   "https://example.com/webhook-direct",
	})
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}

	inbound := mustReceiveInbound(t, msgBus)
	if inbound.ChatID != "conv-direct-42" {
		t.Fatalf("chat_id=%q", inbound.ChatID)
	}
	if inbound.Context.ChatType != "direct" {
		t.Fatalf("chat_type=%q", inbound.Context.ChatType)
	}
	if inbound.SenderID != "openid-user-42" {
		t.Fatalf("sender_id=%q", inbound.SenderID)
	}
	if inbound.Sender.CanonicalID != "dingtalk:openid-user-42" {
		t.Fatalf("sender canonical_id=%q", inbound.Sender.CanonicalID)
	}

	if _, ok := ch.sessionWebhooks.Load("conv-direct-42"); !ok {
		t.Fatal("expected session webhook keyed by conversation_id")
	}
	if _, ok := ch.sessionWebhooks.Load(""); ok {
		t.Fatal("unexpected empty chat_id webhook key")
	}
}

func TestStripLeadingAtMentions(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantOut string
	}{
		{name: "single mention and command", input: "@bot /help", wantOut: "/help"},
		{name: "multiple mentions", input: "@bot @alice /new", wantOut: "/new"},
		{name: "no mention", input: "/help", wantOut: "/help"},
		{name: "mention only", input: "@bot", wantOut: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stripLeadingAtMentions(tt.input)
			if got != tt.wantOut {
				t.Fatalf("stripLeadingAtMentions(%q)=%q want=%q", tt.input, got, tt.wantOut)
			}
		})
	}
}

func TestOnChatBotMessageReceived_GroupHistoryCapturedAndDisallowedSkipped(t *testing.T) {
	store, err := grouphistory.Open(grouphistory.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("open grouphistory: %v", err)
	}
	defer func() { _ = store.Close() }()
	grouphistory.SetDefault(store)
	t.Cleanup(func() { grouphistory.SetDefault(nil) })

	bc := &config.Channel{
		Type:         config.ChannelDingTalk,
		Enabled:      true,
		AllowFrom:    config.FlexibleStringSlice{"staff-allowed"},
		GroupTrigger: config.GroupTriggerConfig{MentionOnly: true},
	}
	ch, msgBus := newTestDingTalkChannel(t, config.DingTalkSettings{}, bc)

	// Disallowed sender must be ignored before group trigger or history capture.
	if _, err := ch.onChatBotMessageReceived(context.Background(), &chatbot.BotCallbackDataModel{
		MsgId:            "msg-stranger",
		Text:             chatbot.BotCallbackDataTextModel{Content: "unauthorized note"},
		SenderStaffId:    "staff-stranger",
		SenderNick:       "Stranger",
		ConversationType: "2",
		ConversationId:   "group-hist",
		SessionWebhook:   "https://example.com/webhook-stranger",
	}); err != nil {
		t.Fatalf("stranger handler error: %v", err)
	}

	// Allowed sender without mention returns early but records group history.
	if _, err := ch.onChatBotMessageReceived(context.Background(), &chatbot.BotCallbackDataModel{
		MsgId:            "msg-passive",
		Text:             chatbot.BotCallbackDataTextModel{Content: "passive chat"},
		SenderStaffId:    "staff-allowed",
		SenderNick:       "Alice",
		ConversationType: "2",
		ConversationId:   "group-hist",
		SessionWebhook:   "https://example.com/webhook-passive",
	}); err != nil {
		t.Fatalf("passive handler error: %v", err)
	}

	select {
	case msg := <-msgBus.InboundChan():
		t.Fatalf("unexpected inbound message before mention: %+v", msg)
	default:
	}
	if _, ok := ch.sessionWebhooks.Load("group-hist"); ok {
		t.Fatal("webhook must not be cached for filtered or unauthorized group messages")
	}

	res, err := store.Query("dingtalk", "", "group-hist", grouphistory.Query{Kind: "messages", Limit: 10})
	if err != nil {
		t.Fatalf("query grouphistory: %v", err)
	}
	if len(res.Messages) != 1 || res.Messages[0].Text != "passive chat" {
		t.Fatalf("group history messages = %+v, want only passive chat", res.Messages)
	}

	// Mentioned allowed sender propagates MessageID and Channel.
	if _, err := ch.onChatBotMessageReceived(context.Background(), &chatbot.BotCallbackDataModel{
		MsgId:            "msg-active",
		Text:             chatbot.BotCallbackDataTextModel{Content: "@bot ping"},
		SenderStaffId:    "staff-allowed",
		SenderNick:       "Alice",
		ConversationType: "2",
		ConversationId:   "group-hist",
		SessionWebhook:   "https://example.com/webhook-active",
		IsInAtList:       true,
	}); err != nil {
		t.Fatalf("active handler error: %v", err)
	}

	inbound := mustReceiveInbound(t, msgBus)
	if inbound.Channel != ch.Name() {
		t.Fatalf("inbound.Channel = %q, want %q", inbound.Channel, ch.Name())
	}
	if inbound.MessageID != "msg-active" {
		t.Fatalf("inbound.MessageID = %q, want msg-active", inbound.MessageID)
	}
	if inbound.Content != "ping" {
		t.Fatalf("inbound.Content = %q, want ping", inbound.Content)
	}
}

func TestOnRawChatBotFrame_ReplyReferenceTextAndRichText(t *testing.T) {
	fake := &fakeDingTalkServer{}
	ch, srv := fake.newChannel(t, config.DingTalkSettings{RobotCode: "cfg-robot"})
	fake.mu.Lock()
	fake.downloadURL = srv.URL + "/assets/quoted.png"
	fake.mu.Unlock()
	ch.remoteMediaClient = srv.Client()
	store := media.NewFileMediaStore()
	ch.SetMediaStore(store)

	t.Run("text reply preserves metadata and author", func(t *testing.T) {
		rawJSON := `{
			"conversationId": "conv-reply-text",
			"conversationType": "1",
			"msgId": "msg-cur-1",
			"senderStaffId": "staff-1",
			"senderNick": "Bob",
			"sessionWebhook": "https://example.com/webhook",
			"text": {
				"content": "agree with this",
				"isReplyMsg": true,
				"repliedMsg": {
					"msgId": "msg-old-1",
					"senderId": "staff-origin",
					"senderNick": "Alice",
					"msgType": "text",
					"content": {"content": "ship on Friday"}
				}
			}
		}`
		if _, err := ch.onRawChatBotFrame(context.Background(), &payload.DataFrame{Data: rawJSON}); err != nil {
			t.Fatalf("onRawChatBotFrame() error = %v", err)
		}
		inbound := mustReceiveInbound(t, fake.msgBus)
		if inbound.Context.ReplyToMessageID != "msg-old-1" {
			t.Fatalf("ReplyToMessageID = %q, want msg-old-1", inbound.Context.ReplyToMessageID)
		}
		if inbound.Context.ReplyToSenderID != "staff-origin" {
			t.Fatalf("ReplyToSenderID = %q, want staff-origin", inbound.Context.ReplyToSenderID)
		}
		ref := inbound.Context.ReplyReference
		if ref == nil {
			t.Fatal("expected ReplyReference")
		}
		if ref.AuthorID != "staff-origin" || ref.AuthorName != "Alice" || ref.Content != "ship on Friday" {
			t.Fatalf("unexpected ReplyReference: %+v", ref)
		}
	})

	t.Run("richtext extracts text summary and downloads image", func(t *testing.T) {
		rawJSON := `{
			"conversationId": "conv-reply-rich",
			"conversationType": "1",
			"msgId": "msg-cur-rich",
			"robotCode": "raw-robot",
			"senderStaffId": "staff-1",
			"senderNick": "Bob",
			"sessionWebhook": "https://example.com/webhook",
			"text": {
				"content": "see quoted",
				"isReplyMsg": true,
				"repliedMsg": {
					"msgId": "msg-old-rich",
					"senderId": "staff-origin",
					"senderNick": "Alice",
					"msgType": "richText",
					"content": {
						"richText": [
							{"text": "first line"},
							{"downloadCode": "dl-rich-1"},
							{"text": "second line"}
						]
					}
				}
			}
		}`
		if _, err := ch.onRawChatBotFrame(context.Background(), &payload.DataFrame{Data: rawJSON}); err != nil {
			t.Fatalf("onRawChatBotFrame() error = %v", err)
		}
		inbound := mustReceiveInbound(t, fake.msgBus)
		ref := inbound.Context.ReplyReference
		if ref == nil {
			t.Fatal("expected ReplyReference")
		}
		if ref.Content != "first line\nsecond line" {
			t.Fatalf("Content = %q, want first line\\nsecond line", ref.Content)
		}
		if len(ref.Images) != 1 || !strings.HasPrefix(ref.Images[0], "media://") {
			t.Fatalf("Images = %v, want 1 media:// ref", ref.Images)
		}
		fake.mu.Lock()
		calls := append([]fakeDownloadCall(nil), fake.downloadCalls...)
		fake.mu.Unlock()
		if len(calls) != 1 || calls[0].DownloadCode != "dl-rich-1" || calls[0].RobotCode != "raw-robot" {
			t.Fatalf("unexpected downloadCalls: %+v", calls)
		}
	})
}

func TestOnRawChatBotFrame_ReplyReferenceImageAndSummariesAndFallback(t *testing.T) {
	fake := &fakeDingTalkServer{}
	ch, srv := fake.newChannel(t, config.DingTalkSettings{RobotCode: "cfg-robot"})
	fake.mu.Lock()
	fake.downloadURL = srv.URL + "/assets/quoted.png"
	fake.mu.Unlock()
	ch.remoteMediaClient = srv.Client()
	store := media.NewFileMediaStore()
	ch.SetMediaStore(store)

	t.Run("picture downloads into media store with config robotCode fallback", func(t *testing.T) {
		rawJSON := `{
			"conversationId": "conv-reply-img",
			"conversationType": "1",
			"msgId": "msg-cur-img",
			"senderStaffId": "staff-1",
			"senderNick": "Bob",
			"sessionWebhook": "https://example.com/webhook",
			"text": {
				"content": "describe this",
				"isReplyMsg": true,
				"repliedMsg": {
					"msgId": "msg-old-img",
					"senderId": "staff-origin",
					"senderNick": "Alice",
					"msgType": "picture",
					"content": {"downloadCode": "dl-img-1"}
				}
			}
		}`
		if _, err := ch.onRawChatBotFrame(context.Background(), &payload.DataFrame{Data: rawJSON}); err != nil {
			t.Fatalf("onRawChatBotFrame() error = %v", err)
		}
		inbound := mustReceiveInbound(t, fake.msgBus)
		ref := inbound.Context.ReplyReference
		if ref == nil || len(ref.Images) != 1 {
			t.Fatalf("expected 1 quoted image, got %+v", ref)
		}
		localPath, err := store.Resolve(ref.Images[0])
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		body, err := os.ReadFile(localPath)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		if string(body) != "fake-quoted-png-bytes" {
			t.Fatalf("image bytes = %q, want fake-quoted-png-bytes", string(body))
		}
		fake.mu.Lock()
		last := fake.downloadCalls[len(fake.downloadCalls)-1]
		fake.mu.Unlock()
		if last.RobotCode != "cfg-robot" || last.Token != "token-abc" || last.DownloadCode != "dl-img-1" {
			t.Fatalf("unexpected download call: %+v", last)
		}
	})

	t.Run("file audio video summaries", func(t *testing.T) {
		cases := []struct {
			name     string
			replied  string
			wantKind string
			wantName string
			wantText string
		}{
			{
				name:     "file",
				replied:  `{"msgId":"m-f","msgType":"file","content":{"fileName":"report.pdf"}}`,
				wantKind: "file",
				wantName: "report.pdf",
			},
			{
				name:     "audio with recognition",
				replied:  `{"msgId":"m-a","msgType":"audio","content":{"recognition":"hello voice"}}`,
				wantKind: "audio",
				wantName: "audio",
				wantText: "hello voice",
			},
			{
				name:     "video",
				replied:  `{"msgId":"m-v","msgType":"video","content":{"fileName":"clip.mp4"}}`,
				wantKind: "video",
				wantName: "clip.mp4",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rawJSON := `{"conversationId":"conv-sum","conversationType":"1","msgId":"msg-sum","senderStaffId":"staff-1","sessionWebhook":"https://example.com/webhook","text":{"content":"ok","isReplyMsg":true,"repliedMsg":` + tc.replied + `}}`
				if _, err := ch.onRawChatBotFrame(context.Background(), &payload.DataFrame{Data: rawJSON}); err != nil {
					t.Fatalf("onRawChatBotFrame() error = %v", err)
				}
				inbound := mustReceiveInbound(t, fake.msgBus)
				ref := inbound.Context.ReplyReference
				if ref == nil || len(ref.Attachments) != 1 {
					t.Fatalf("expected 1 attachment summary, got %+v", ref)
				}
				if ref.Attachments[0].Kind != tc.wantKind || ref.Attachments[0].Name != tc.wantName {
					t.Fatalf("attachment = %+v, want kind=%q name=%q", ref.Attachments[0], tc.wantKind, tc.wantName)
				}
				if ref.Content != tc.wantText {
					t.Fatalf("content = %q, want %q", ref.Content, tc.wantText)
				}
			})
		}
	})

	t.Run("card and malformed repliedMsg degrade safely", func(t *testing.T) {
		cases := []struct {
			name       string
			textObj    string
			wantReason string
		}{
			{
				name:       "interactive card never inspected",
				textObj:    `"repliedMsg":{"msgId":"m-card","msgType":"interactiveCard","content":{"cardData":"secret"}}`,
				wantReason: "unsupported",
			},
			{
				name:       "malformed repliedMsg string",
				textObj:    `"repliedMsg":"not-an-object"`,
				wantReason: "unsupported",
			},
			{
				name:       "missing repliedMsg payload",
				textObj:    `"repliedMsg":null`,
				wantReason: "not-delivered",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rawJSON := `{"conversationId":"conv-deg","conversationType":"1","msgId":"msg-deg","senderStaffId":"staff-1","sessionWebhook":"https://example.com/webhook","text":{"content":"ok","isReplyMsg":true,` + tc.textObj + `}}`
				if _, err := ch.onRawChatBotFrame(context.Background(), &payload.DataFrame{Data: rawJSON}); err != nil {
					t.Fatalf("onRawChatBotFrame() error = %v", err)
				}
				inbound := mustReceiveInbound(t, fake.msgBus)
				ref := inbound.Context.ReplyReference
				if ref == nil {
					t.Fatal("expected ReplyReference")
				}
				if ref.UnavailableReason != tc.wantReason {
					t.Fatalf("UnavailableReason = %q, want %q", ref.UnavailableReason, tc.wantReason)
				}
				if ref.Content != "" || len(ref.Images) != 0 {
					t.Fatalf("expected empty content/images on degradation, got %+v", ref)
				}
			})
		}
	})

	t.Run("download api failure does not block inbound message", func(t *testing.T) {
		fake.mu.Lock()
		fake.downloadFail = true
		fake.mu.Unlock()
		defer func() {
			fake.mu.Lock()
			fake.downloadFail = false
			fake.mu.Unlock()
		}()

		rawJSON := `{
			"conversationId": "conv-fail",
			"conversationType": "1",
			"msgId": "msg-fail",
			"senderStaffId": "staff-1",
			"sessionWebhook": "https://example.com/webhook",
			"text": {
				"content": "still deliver me",
				"isReplyMsg": true,
				"repliedMsg": {
					"msgId": "msg-old-fail",
					"msgType": "picture",
					"content": {"downloadCode": "dl-fail"}
				}
			}
		}`
		if _, err := ch.onRawChatBotFrame(context.Background(), &payload.DataFrame{Data: rawJSON}); err != nil {
			t.Fatalf("onRawChatBotFrame() error = %v", err)
		}
		inbound := mustReceiveInbound(t, fake.msgBus)
		if inbound.Content != "still deliver me" {
			t.Fatalf("content = %q, want still deliver me", inbound.Content)
		}
		if inbound.Context.ReplyReference == nil ||
			inbound.Context.ReplyReference.UnavailableReason != "not-delivered" {
			t.Fatalf("expected not-delivered fallback, got %+v", inbound.Context.ReplyReference)
		}
	})
}
