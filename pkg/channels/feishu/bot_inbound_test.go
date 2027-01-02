//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

func botEvent(id string) *larkim.P2MessageReceiveV1 {
	e := mergeEvent(id, "text", `{"text":"@_user_1 explain"}`)
	e.EventV2Base = &larkevent.EventV2Base{Schema: "2.0", Header: &larkevent.EventHeader{
		EventID: id, EventType: "im.message.receive_v1", AppID: "cli_test", TenantKey: "tenant",
	}}
	e.Event.Sender.SenderType = strPtr("bot")
	e.Event.Message.Mentions = []*larkim.MentionEvent{
		{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("self")}},
	}
	return e
}

func botTestChannel(t *testing.T, url string) (*FeishuChannel, *bus.MessageBus) {
	t.Helper()
	ch, b := mergeTestChannel(t, true, url)
	ch.SetRunning(true)
	ch.botOpenID.Store("self")
	ch.config.AppID = "cli_test"
	ch.config.BotInbound = &config.FeishuBotInboundConfig{Enabled: true, Rules: []config.FeishuBotInboundRule{
		{ChatID: "chat", SenderOpenID: "sender"}, {ChatID: "other", SenderOpenID: "second"},
	}}
	return ch, b
}

func TestFeishuDeliveryBotDispatchAndTextReply(t *testing.T) {
	h, url := newCardKitTestServer(t)
	ch, b := botTestChannel(t, url)
	ch.config.ReplyInThread, ch.config.ReplyAttachments, ch.config.Streaming.Enabled = true, true, true
	e := botEvent("original")
	e.Event.Message.ParentId = strPtr("quoted")
	e.Event.Message.ThreadId = strPtr("thread")
	d := ch.newEventDispatcher()
	for _, eventID := range []string{"one", "two"} {
		e.EventV2Base.Header.EventID = eventID
		body, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = d.Do(t.Context(), body); err != nil {
			t.Fatal(err)
		}
	}
	msg := mergeReceive(t, b)
	in := msg.Context
	if !in.BotSender || !in.Mentioned || in.ThreadID() != "thread" || in.SenderID != "sender" ||
		in.SpaceID != "tenant" || in.ReplyReference != nil || msg.Content != "explain" || !in.BotAllowed() ||
		len(b.InboundChan()) != 0 || len(h.snapshot()) != 0 {
		t.Fatalf("unexpected bot request: %+v", msg)
	}
	defer in.BotDone()
	ctx := bus.WithStreamTarget(t.Context(), &in)
	if stream, _ := ch.BeginStream(ctx, in.ChatID); stream != nil {
		t.Fatal("bot started a stream")
	}
	if id, err := ch.SendPlaceholder(ctx, in.ChatID); err != nil || id != "" {
		t.Fatalf("placeholder: %q %v", id, err)
	}
	out := bus.OutboundMessage{ChatID: in.ChatID, Context: in, Content: `reply <at user_id="all">everyone</at>`}
	ids, err := ch.Send(t.Context(), out)
	if err != nil || len(ids) != 1 || ids[0] != "msg1" {
		t.Fatalf("reply: %v %v", ids, err)
	}
	requests := h.snapshot()
	if len(requests) != 1 || !strings.HasSuffix(requests[0].path, "/original/reply") ||
		requests[0].body["msg_type"] != "text" ||
		requests[0].body["reply_in_thread"] != true {
		t.Fatalf("wrong delivery: %+v", requests)
	}
	var text struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(requests[0].body["content"].(string)), &text); err != nil ||
		strings.Contains(text.Text, "<at") || !strings.Contains(text.Text, "everyone") {
		t.Fatalf("unsafe reply %q", text.Text)
	}
	for _, id := range []string{"a", "a", "b"} {
		if err := ch.handleMessageReceive(t.Context(), botEvent(id)); err != nil {
			t.Fatal(err)
		}
	}
	if !in.BotAllowed() {
		t.Fatal("redelivery counted as a fresh echo")
	}
	if err := ch.handleMessageReceive(t.Context(), botEvent("c")); err != nil {
		t.Fatal(err)
	}
	if in.BotAllowed() || len(b.InboundChan()) != 0 {
		t.Fatal("three rapid replies did not pause the rule")
	}
}

func TestFeishuDeliveryBotRejections(t *testing.T) {
	h, url := newCardKitTestServer(t)
	for name, mutate := range map[string]func(*FeishuChannel, *larkim.P2MessageReceiveV1){
		"disabled":   func(c *FeishuChannel, _ *larkim.P2MessageReceiveV1) { c.config.BotInbound.Enabled = false },
		"wrong pair": func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) { e.Event.Message.ChatId = strPtr("other") },
		"wrong source": func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			e.Event.Sender.SenderId.OpenId = strPtr("second")
		},
		"wrong app":     func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) { e.EventV2Base.Header.AppID = "sender" },
		"other tenant":  func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) { e.EventV2Base.Header.TenantKey = "different" },
		"no header":     func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) { e.EventV2Base = nil },
		"no message id": func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) { e.Event.Message.MessageId = nil },
		"direct":        func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) { e.Event.Message.ChatType = strPtr("p2p") },
		"self": func(c *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			c.botOpenID.Store("sender")
			e.Event.Message.Mentions[0].Id.OpenId = strPtr("sender")
		},
		"unknown self": func(c *FeishuChannel, _ *larkim.P2MessageReceiveV1) { c.botOpenID.Store("") },
		"no open id": func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			e.Event.Sender.SenderId = &larkim.UserId{UserId: strPtr("sender")}
		},
		"only text": func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) { e.Event.Message.Mentions = nil },
		"auto topic": func(c *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			c.config.AutoTopicOnMention = true
			c.autoTopicRoots.Store(topicRoot{"chat", "root"}, struct{}{})
			e.Event.Message.RootId, e.Event.Message.ThreadId = strPtr("root"), strPtr("thread")
			e.Event.Message.Mentions[0].Id.OpenId = strPtr("other")
		},
		"empty": func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			e.Event.Message.Content = strPtr(`{"text":"@_user_1"}`)
		},
		"command": func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			e.Event.Message.Content = strPtr(`{"text":"@_user_1 /new"}`)
		},
		"file": func(_ *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			e.Event.Message.MessageType = strPtr("file")
			e.Event.Message.Content = strPtr(`{"file_key":"key"}`)
		},
		"parent": func(c *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			c.rememberSent("chat", "reply")
			e.Event.Message.ParentId = strPtr("reply")
		},
		"root": func(c *FeishuChannel, e *larkim.P2MessageReceiveV1) {
			c.rememberSent("chat", "reply")
			e.Event.Message.RootId = strPtr("reply")
		},
	} {
		t.Run(name, func(t *testing.T) {
			ch, b := botTestChannel(t, url)
			e := botEvent("input")
			mutate(ch, e)
			if err := ch.handleMessageReceive(t.Context(), e); err != nil {
				t.Fatal(err)
			}
			if len(b.InboundChan()) != 0 || len(b.OutboundChan()) != 0 || len(h.snapshot()) != 0 {
				t.Fatal("rejected input triggered work")
			}
		})
	}
}

func TestFeishuDeliveryBotFilteredReplyChain(t *testing.T) {
	for _, kind := range []string{"empty", "unmentioned", "command", "file"} {
		t.Run(kind, func(t *testing.T) {
			ch, b := botTestChannel(t, "http://127.0.0.1:1")
			// Only B is ours. No active cooldown can mask a missing link.
			ch.rememberSent("chat", "B")
			middle, next := botEvent("C"), botEvent("D")
			m := middle.Event.Message
			m.ParentId, m.RootId = strPtr("B"), strPtr("A")
			switch kind {
			case "empty":
				m.Content = strPtr(`{"text":"@_user_1"}`)
			case "unmentioned":
				m.Mentions = nil
			case "command":
				m.Content = strPtr(`{"text":"@_user_1 /stop"}`)
			case "file":
				m.MessageType = strPtr("file")
			}
			next.Event.Message.ParentId, next.Event.Message.RootId = strPtr("C"), strPtr("A")
			for _, event := range []*larkim.P2MessageReceiveV1{middle, next, botEvent("independent")} {
				if err := ch.handleMessageReceive(t.Context(), event); err != nil {
					t.Fatal(err)
				}
			}
			got := mergeReceive(t, b)
			defer got.Context.BotDone()
			if got.MessageID != "independent" || len(b.InboundChan()) != 0 {
				t.Fatalf("unexpected request %q after filtered reply", got.MessageID)
			}
		})
	}
}

func TestFeishuDeliveryBotMultiDigitMentions(t *testing.T) {
	ch, b := botTestChannel(t, "http://127.0.0.1:1")
	for _, text := range []string{"", "keep 10 items"} {
		e := botEvent("mentions-" + text)
		m := e.Event.Message
		m.Mentions = append(m.Mentions, &larkim.MentionEvent{Key: strPtr("@_user_10")})
		m.Content = strPtr(`{"text":"@_user_1 @_user_10 ` + text + `"}`)
		if err := ch.handleMessageReceive(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	got := mergeReceive(t, b)
	defer got.Context.BotDone()
	if got.Content != "keep 10 items" || len(b.InboundChan()) != 0 {
		t.Fatalf("unexpected request after stripping mentions: %q", got.Content)
	}
}

func TestFeishuDeliveryBotCannotOverrideGroupPolicy(t *testing.T) {
	ch, b := botTestChannel(t, "http://127.0.0.1:1")
	ch.config.InboundMerge = nil
	ch.BaseChannel = channels.NewBaseChannel("work", ch.config, b, []string{"human"})
	ch.SetRunning(true)
	e := botEvent("denied")
	if err := ch.handleMessageReceive(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if len(b.InboundChan()) != 0 {
		t.Fatal("bot rule overrode allow_from")
	}
	e = botEvent("ordinary")
	e.Event.Sender.SenderType = strPtr("user")
	e.Event.Sender.SenderId.OpenId = strPtr("human")
	if err := ch.handleMessageReceive(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	msg := mergeReceive(t, b)
	if msg.Context.BotSender || msg.SenderID != "human" || msg.Content != "explain" {
		t.Fatalf("unexpected human message: %+v", msg)
	}
}

func TestFeishuDeliveryBotRateAndIsolation(t *testing.T) {
	var gate botInboundGate
	at := time.Unix(1000, 0)
	rule := config.FeishuBotInboundRule{ChatID: "chat", SenderOpenID: "source"}
	var wg sync.WaitGroup
	won := make(chan bus.InboundContext, 16)
	for i := range 16 {
		wg.Go(func() {
			in := bus.InboundContext{ChatID: "chat", MessageID: fmt.Sprint(i)}
			if gate.reserve(rule, &in, at) == "" {
				won <- in
			}
		})
	}
	wg.Wait()
	if len(won) != 1 {
		t.Fatalf("admitted %d simultaneous turns", len(won))
	}
	first := <-won
	if gate.reserve(rule, &bus.InboundContext{ChatID: "chat", MessageID: "slow"}, at.Add(time.Minute)) == "" {
		t.Fatal("overlapping turn")
	}
	first.BotDone()
	if reason := gate.reserve(rule, &first, at.Add(time.Minute)); reason != "duplicate" {
		t.Fatalf("replay: %s", reason)
	}
	if gate.reserve(rule, &bus.InboundContext{ChatID: "chat", MessageID: "early"}, at.Add(29*time.Second)) == "" {
		t.Fatal("cooldown skipped")
	}
	next := bus.InboundContext{ChatID: "chat", MessageID: "next"}
	if reason := gate.reserve(rule, &next, at.Add(30*time.Second)); reason != "" {
		t.Fatalf("boundary: %s", reason)
	}
	rule.ChatID = "other"
	if reason := gate.reserve(rule, &bus.InboundContext{ChatID: "other", MessageID: "next"}, at); reason != "" {
		t.Fatalf("cross-group interference: %s", reason)
	}
}

func TestFeishuDeliveryBotReciprocalRules(t *testing.T) {
	cfg := &config.Config{Channels: config.ChannelsConfig{}}
	for name, source := range map[string]string{"self": "sender", "sender": "self"} {
		bc := &config.Channel{Type: config.ChannelFeishu, Enabled: true, Settings: config.RawNode(`{}`)}
		if err := bc.Decode(&config.FeishuSettings{
			AppID:     "cli_test",
			AppSecret: *config.NewSecureString("test"),
			BotInbound: &config.FeishuBotInboundConfig{
				Enabled: true,
				Rules:   []config.FeishuBotInboundRule{{ChatID: "chat", SenderOpenID: source}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		cfg.Channels[name] = bc
	}
	b := bus.NewMessageBus()
	defer b.Close()
	manager, err := channels.NewManager(cfg, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func(name string) *FeishuChannel {
		t.Helper()
		channel, ok := manager.GetChannel(name)
		if !ok {
			t.Fatalf("missing channel %s", name)
		}
		ch := channel.(*FeishuChannel)
		ch.botOpenID.Store(name)
		ch.SetRunning(true)
		return ch
	}
	ch, peer := get("self"), get("sender")
	e := botEvent("reciprocal")
	if err := ch.handleMessageReceive(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if len(b.InboundChan()) != 0 {
		t.Fatal("reciprocal rule accepted")
	}
	peer.config.BotInbound.Enabled = false
	e = botEvent("oneway")
	e.Event.Message.MessageType = strPtr("post")
	e.Event.Message.Content = strPtr(
		`{"content":[[{"tag":"at","user_id":"@_user_1"},{"tag":"text","text":"explain"},{"tag":"img","image_key":"key"}]]}`,
	)
	if err := ch.handleMessageReceive(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	msg := mergeReceive(t, b)
	defer msg.Context.BotDone()
	if msg.Channel != "self" || msg.Content != "explain" || len(msg.Media) != 0 || !msg.Context.BotAllowed() {
		t.Fatalf("one-way request: %+v", msg)
	}
	manager.UnregisterChannel("self")
	if msg.Context.BotAllowed() {
		t.Fatal("retired channel still authorized")
	}
}
