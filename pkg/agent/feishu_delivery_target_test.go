package agent

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func feishuDeliveryMessage(channel, message, topic string) bus.InboundMessage {
	return testInboundMessage(bus.InboundMessage{
		Channel: channel, ChatID: "oc_shared", SenderID: "ou_user", Content: message,
		Context: bus.InboundContext{
			Channel: channel, ChatID: "oc_shared", ChatType: "group", SenderID: "ou_user",
			MessageID: message, TopicID: topic, Mentioned: true,
			Raw: map[string]string{"thread_id": topic, "root_id": "root_" + topic},
		},
	})
}

func assertFeishuDeliveryTarget(t *testing.T, got, want bus.InboundContext) {
	t.Helper()
	if got.Channel != want.Channel || got.ChatID != want.ChatID || got.ChatType != want.ChatType ||
		got.MessageID != want.MessageID || got.TopicID != want.TopicID || got.Mentioned != want.Mentioned ||
		got.Raw["thread_id"] != want.Raw["thread_id"] || got.Raw["root_id"] != want.Raw["root_id"] {
		t.Fatalf("delivery target = %+v, want %+v", got, want)
	}
}

func TestFeishuRoutedStreamFallbackPreservesEachTarget(t *testing.T) {
	cfg := newConfiguredStreamingTestConfig(t, true, true, nil)
	for _, name := range []string{"office", "support"} {
		cfg.Channels[name] = &config.Channel{
			Type: config.ChannelFeishu, Enabled: true,
			Settings: config.RawNode(`{"streaming":{"enabled":true}}`),
		}
	}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	b := bus.NewMessageBus()
	recorder := &turnStreamRecorder{finalErr: bus.ErrStreamFallback}
	b.SetStreamDelegate(recorder)
	al := NewAgentLoop(cfg, b, &configuredStreamingProvider{})
	t.Cleanup(al.Close)
	messages := []bus.InboundMessage{
		feishuDeliveryMessage("office", "om_first", "thread_a"),
		feishuDeliveryMessage("office", "om_second", "thread_b"),
		feishuDeliveryMessage("support", "om_third", "thread_c"),
	}
	for _, msg := range messages {
		al.processMessageSync(t.Context(), msg)
		select {
		case out := <-b.OutboundChan():
			if out.Content != "stream response" || out.Channel != msg.Channel || out.ChatID != msg.ChatID {
				t.Fatalf("unexpected ordinary fallback: %+v", out)
			}
			assertFeishuDeliveryTarget(t, out.Context, msg.Context)
		default:
			t.Fatal("missing ordinary fallback")
		}
	}
	if len(recorder.targets) != len(messages) {
		t.Fatalf("stream opens = %d, want %d", len(recorder.targets), len(messages))
	}
	for i, msg := range messages {
		assertFeishuDeliveryTarget(t, recorder.targets[i], msg.Context)
	}
}

func TestFeishuQueuedInboundRetainsDeliveryTarget(t *testing.T) {
	cfg := newConfiguredStreamingTestConfig(t, false, false, nil)
	cfg.Channels["office"] = &config.Channel{Type: config.ChannelFeishu, Enabled: true}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	b := bus.NewMessageBus()
	al := NewAgentLoop(cfg, b, &configuredStreamingProvider{})
	t.Cleanup(al.Close)
	msg := feishuDeliveryMessage("office", "om_queued", "thread_queued")
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	if !al.enqueuePendingInbound(target.sessionKey, msg) {
		t.Fatal("failed to queue inbound message")
	}
	al.drainPendingInbound(target.sessionKey)
	select {
	case queued := <-b.InboundChan():
		al.processMessageSync(t.Context(), queued)
	default:
		t.Fatal("queued inbound message was not republished")
	}
	select {
	case out := <-b.OutboundChan():
		if out.Content != "chat response" || out.Channel != msg.Channel || out.ChatID != msg.ChatID {
			t.Fatalf("unexpected queued response: %+v", out)
		}
		assertFeishuDeliveryTarget(t, out.Context, msg.Context)
	default:
		t.Fatal("missing queued response")
	}
}

func TestFeishuSteeringContinuesEachDestination(t *testing.T) {
	cfg := newConfiguredStreamingTestConfig(t, false, false, nil)
	cfg.Channels["office"] = &config.Channel{Type: config.ChannelFeishu, Enabled: true}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	b := bus.NewMessageBus()
	al := NewAgentLoop(cfg, b, &configuredStreamingProvider{})
	t.Cleanup(al.Close)
	al.SetSteeringMode(SteeringAll)
	first := feishuDeliveryMessage("office", "om_first", "thread_a")
	second := feishuDeliveryMessage("office", "om_second", "thread_b")
	third := feishuDeliveryMessage("office", "om_third", "thread_b")
	fourth := feishuDeliveryMessage("office", "om_fourth", "thread_c")
	fifth := feishuDeliveryMessage("office", "om_fifth", "")
	fifth.Context.Raw = nil
	sixth := feishuDeliveryMessage("office", "om_sixth", "")
	sixth.Context.Raw = nil
	seventh := feishuDeliveryMessage("office", "om_seventh", "thread_d")
	seventh.ChatID = "oc_other"
	seventh.Context.ChatID = seventh.ChatID
	target, err := al.resolveMessageTarget(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range []bus.InboundMessage{second, third, fourth, fifth, sixth, seventh} {
		if err := al.enqueueSteeringMessageWithContext(target.sessionKey, target.agent.ID,
			providers.Message{Role: "user", Content: msg.Content}, &msg.Context); err != nil {
			t.Fatal(err)
		}
	}
	al.runTurnWithSteering(t.Context(), first, target)
	for _, want := range []bus.InboundMessage{first, third, fourth, fifth, sixth, seventh} {
		select {
		case out := <-b.OutboundChan():
			if out.Content != "chat response" || out.Channel != want.Channel || out.ChatID != want.ChatID {
				t.Fatalf("unexpected steering response: %+v", out)
			}
			assertFeishuDeliveryTarget(t, out.Context, want.Context)
		default:
			t.Fatalf("missing response for %s", want.Context.MessageID)
		}
	}
	select {
	case out := <-b.OutboundChan():
		t.Fatalf("unexpected additional response: %+v", out)
	default:
	}
}
