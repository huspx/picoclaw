//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"testing"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

func strPtr(value string) *string { return &value }

func TestAutoTopicMentionRequiresKnownRoot(t *testing.T) {
	ch := &FeishuChannel{config: &config.FeishuSettings{AutoTopicOnMention: true}}
	message := &larkim.EventMessage{
		ChatId:   strPtr("oc_group"),
		ThreadId: strPtr("omt_1"),
		RootId:   strPtr("om_root_1"),
	}

	if ch.autoTopicMention(message) {
		t.Fatal("unknown thread root must not count as a mention")
	}

	ch.autoTopicRoots.Store(topicRoot{"oc_group", "om_root_1"}, struct{}{})
	if !ch.autoTopicMention(message) {
		t.Fatal("recorded thread root should count as a mention")
	}

	if ch.autoTopicMention(&larkim.EventMessage{RootId: strPtr("om_root_1")}) {
		t.Fatal("message outside a thread must not count as a mention")
	}

	ch.config.AutoTopicOnMention = false
	if ch.autoTopicMention(message) {
		t.Fatal("disabled auto_topic_on_mention must not count")
	}
}

func TestOutboundSendOptionsAutoTopic(t *testing.T) {
	ch := &FeishuChannel{config: &config.FeishuSettings{AutoTopicOnMention: true}}
	for _, tc := range []struct {
		name         string
		in           bus.InboundContext
		target, root string
	}{
		{"mention", bus.InboundContext{ChatType: "group", MessageID: "user", Mentioned: true}, "user", "user"},
		{"existing topic", bus.InboundContext{ChatType: "group", MessageID: "child", Raw: map[string]string{"thread_id": "topic", "root_id": "root"}}, "child", "root"},
		{"structured topic", bus.InboundContext{ChatType: "group", TopicID: "topic", MessageID: "child"}, "child", "child"},
		{"missing message", bus.InboundContext{ChatType: "group", TopicID: "topic", Raw: map[string]string{"root_id": "root"}}, "root", "root"},
		{"reply only", bus.InboundContext{ChatType: "group", TopicID: "topic", ReplyToMessageID: "parent"}, "parent", "parent"},
		{"plain group", bus.InboundContext{ChatType: "group", MessageID: "user"}, "", ""},
		{"direct", bus.InboundContext{ChatType: "direct", MessageID: "user", Mentioned: true}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts, err := ch.outboundSendOptions(bus.OutboundMessage{Context: tc.in})
			if err != nil || opts.replyInThread != (tc.target != "") || opts.replyToMessageID != tc.target ||
				opts.autoTopicRoot != tc.root {
				t.Fatalf("opts = %+v, err = %v", opts, err)
			}
		})
	}
}

func TestFeishuMenuPanelCommandWhitelist(t *testing.T) {
	for _, command := range []string{"/status", "/help", "/new", "/model", "/history", "/context", "/menu", "/m"} {
		if !isFeishuMenuPanelCommand(command) {
			t.Fatalf("isFeishuMenuPanelCommand(%q) = false", command)
		}
		if !isFeishuMenuPanelCommandForChatType(command, "direct") {
			t.Fatalf("isFeishuMenuPanelCommandForChatType(%q, direct) = false", command)
		}
	}
	for _, command := range []string{"status", "/clear", "/shell rm -rf /", ""} {
		if isFeishuMenuPanelCommand(command) {
			t.Fatalf("isFeishuMenuPanelCommand(%q) = true", command)
		}
	}
	for _, chatType := range []string{"group", ""} {
		for _, command := range []string{"/session", "/workspace", "/model"} {
			if isFeishuMenuPanelCommandForChatType(command, chatType) {
				t.Fatalf("isFeishuMenuPanelCommandForChatType(%q, %q) = true", command, chatType)
			}
		}
		for _, command := range []string{"/status", "/help", "/menu", "/m"} {
			if !isFeishuMenuPanelCommandForChatType(command, chatType) {
				t.Fatalf("isFeishuMenuPanelCommandForChatType(%q, %q) = false", command, chatType)
			}
		}
	}
}

func TestHandleCardActionTriggerInheritsChatTypeAndChannelName(t *testing.T) {
	msgBus := bus.NewMessageBus()
	defer msgBus.Close()

	cfg := &config.FeishuSettings{NativeCommandPanel: true}
	ch := &FeishuChannel{
		BaseChannel: channels.NewBaseChannel("feishu", cfg, msgBus, []string{"feishu_alt:u_1"}),
		config:      cfg,
	}
	ch.SetName("feishu_alt")
	ch.lastInbound.Store("oc_group", bus.InboundContext{ChatType: "group"})

	makeMenuEvent := func(chatID, command string) *callback.CardActionTriggerEvent {
		return &callback.CardActionTriggerEvent{
			Event: &callback.CardActionTriggerRequest{
				Operator: &callback.Operator{
					UserID: strPtr("u_1"),
					OpenID: "ou_1",
				},
				Action: &callback.CallBackAction{
					Value: map[string]any{"command": command},
				},
				Context: &callback.Context{
					OpenChatID:    chatID,
					OpenMessageID: "om_menu_1",
				},
			},
		}
	}

	// Group chat filters DirectOnly commands on click.
	if _, err := ch.handleCardActionTrigger(context.Background(), makeMenuEvent("oc_group", "/model")); err != nil {
		t.Fatalf("handleCardActionTrigger(/model, group) error = %v", err)
	}
	// Unknown chat (missing lastInbound) fails closed for DirectOnly commands.
	if _, err := ch.handleCardActionTrigger(context.Background(), makeMenuEvent("oc_unknown", "/model")); err != nil {
		t.Fatalf("handleCardActionTrigger(/model, unknown) error = %v", err)
	}
	// Allowed command in group inherits ChatType and uses c.Name().
	if _, err := ch.handleCardActionTrigger(context.Background(), makeMenuEvent("oc_group", "/status")); err != nil {
		t.Fatalf("handleCardActionTrigger(/status, group) error = %v", err)
	}

	select {
	case msg := <-msgBus.InboundChan():
		if msg.Channel != "feishu_alt" {
			t.Fatalf("Channel = %q, want feishu_alt", msg.Channel)
		}
		if msg.Context.ChatType != "group" {
			t.Fatalf("ChatType = %q, want group", msg.Context.ChatType)
		}
		if msg.Sender.Platform != "feishu_alt" || msg.Sender.CanonicalID != "feishu_alt:u_1" {
			t.Fatalf("unexpected sender: %+v", msg.Sender)
		}
		if msg.Content != "/status" {
			t.Fatalf("Content = %q, want /status", msg.Content)
		}
	default:
		t.Fatal("expected /status menu action to be published")
	}

	// NativeCommandPanel disabled ignores menu callbacks.
	ch.config.NativeCommandPanel = false
	if _, err := ch.handleCardActionTrigger(context.Background(), makeMenuEvent("oc_group", "/status")); err != nil {
		t.Fatalf("handleCardActionTrigger(disabled) error = %v", err)
	}
	select {
	case msg := <-msgBus.InboundChan():
		t.Fatalf("unexpected message when native_command_panel is disabled: %+v", msg)
	default:
	}
}

func TestIsNewSessionCommand(t *testing.T) {
	for _, content := range []string{"/new", "/new chat title", "/reset"} {
		if !isNewSessionCommand(content) {
			t.Fatalf("isNewSessionCommand(%q) = false", content)
		}
	}
	for _, content := range []string{"new", "/news", "/status", ""} {
		if isNewSessionCommand(content) {
			t.Fatalf("isNewSessionCommand(%q) = true", content)
		}
	}
}

func TestUnrelatedOutboundDoesNotAdoptLastMention(t *testing.T) {
	srv := newFeishuTestServer(t)
	ch := newTestFeishuChannel(t, srv.server.URL, &config.FeishuSettings{AutoTopicOnMention: true})
	ch.lastInbound.Store("oc_chat", bus.InboundContext{ChatType: "group", MessageID: "om_later", Mentioned: true})
	_, err := ch.Send(t.Context(), bus.OutboundMessage{ChatID: "oc_chat", Content: "scheduled update"})
	if err != nil || len(srv.creates()) != 1 || len(srv.replies()) != 0 {
		t.Fatalf("unrelated message used the latest mention: %v, %v", srv.snapshot(), err)
	}
}
