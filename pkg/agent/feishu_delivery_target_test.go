package agent

import (
	"context"
	"strings"
	"testing"
	"time"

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

func newThreadTestLoop(t *testing.T, settings string, provider providers.LLMProvider) (*AgentLoop, *bus.MessageBus) {
	t.Helper()
	cfg := newConfiguredStreamingTestConfig(t, false, false, nil)
	cfg.Voice.EchoTranscription = true
	cfg.Channels["office"] = &config.Channel{
		Type: config.ChannelFeishu, Enabled: true,
		Settings: config.RawNode(settings), MessageMode: config.MessageModeQueue,
	}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	b := bus.NewMessageBus()
	al := NewAgentLoop(cfg, b, provider)
	t.Cleanup(al.Close)
	al.SetSteeringMode(SteeringAll)
	return al, b
}

func TestFeishuSteeringUsesInstancePolicy(t *testing.T) {
	for _, tc := range []struct {
		name, settings    string
		mention, separate bool
	}{
		{"forced without mention", `{"reply_in_thread":true}`, false, true},
		{"ordinary mentions", `{}`, true, false},
		{"automatic without mention", `{"auto_topic_on_mention":true}`, false, false},
		{"automatic mentions", `{"auto_topic_on_mention":true}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			al, b := newThreadTestLoop(t, tc.settings, &configuredStreamingProvider{})
			a, next := feishuDeliveryMessage("office", "om_a", ""), feishuDeliveryMessage("office", "om_b", "")
			a.Context.Raw, next.Context.Raw = nil, nil
			a.Context.Mentioned, next.Context.Mentioned = tc.mention, tc.mention
			target, err := al.resolveMessageTarget(a)
			if err != nil {
				t.Fatal(err)
			}
			if err := al.enqueueSteeringMessageWithContext(target.sessionKey, target.agent.ID,
				providers.Message{Role: "user", Content: next.Content}, &next.Context); err != nil {
				t.Fatal(err)
			}
			al.runTurnWithSteering(t.Context(), a, target)
			want := []bus.InboundMessage{a}
			if tc.separate {
				want = append(want, next)
			}
			for _, msg := range want {
				select {
				case out := <-b.OutboundChan():
					assertFeishuDeliveryTarget(t, out.Context, msg.Context)
				default:
					t.Fatalf("missing reply to %s", msg.Context.MessageID)
				}
			}
			select {
			case out := <-b.OutboundChan():
				t.Fatalf("unexpected extra reply to %s", out.Context.MessageID)
			default:
			}
		})
	}
}

func runThreadTestLoop(t *testing.T, al *AgentLoop) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- al.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("AgentLoop did not stop")
		}
	})
}

func expectThreadReply(t *testing.T, b *bus.MessageBus, msg bus.InboundMessage) string {
	t.Helper()
	select {
	case out := <-b.OutboundChan():
		assertFeishuDeliveryTarget(t, out.Context, msg.Context)
		if out.Content == "" {
			t.Fatal("empty reply")
		}
		return out.Content
	case <-time.After(5 * time.Second):
		t.Fatalf("missing reply to %s", msg.Context.MessageID)
		return ""
	}
}

func TestFeishuTranscriptAndImagePromptKeepOrigin(t *testing.T) {
	al, _ := newThreadTestLoop(t, `{"auto_topic_on_mention":true}`, &configuredStreamingProvider{})
	cm := &recordingChannelManager{}
	al.channelManager = cm
	audio := feishuDeliveryMessage("office", "om_audio", "topic_audio")
	audio.Context.ReplyToMessageID = "om_parent"
	audio.Context.ReplyReference = &bus.ReplyReference{Content: "inbound quote"}
	al.sendTranscriptionFeedback(t.Context(), &audio, []string{"voice text"})
	image := feishuDeliveryMessage("office", "om_image", "")
	image.Context.Raw = nil
	ts := &turnState{channel: image.Channel, chatID: image.ChatID}
	ts.opts.Dispatch.InboundContext = &image.Context
	if err := al.sendImagePromptNotice(
		withTurnState(t.Context(), ts),
		image.Channel,
		image.ChatID,
		"image prompt",
	); err != nil {
		t.Fatal(err)
	}
	if len(cm.confirmed) != 2 {
		t.Fatalf("expected transcript and prompt, got %d messages", len(cm.confirmed))
	}
	transcript, prompt := cm.confirmed[0], cm.confirmed[1]
	assertFeishuDeliveryTarget(t, transcript.Context, audio.Context)
	if transcript.Context.ReplyReference != nil || transcript.ReplyToMessageID != "om_audio" ||
		transcript.Context.ReplyToMessageID != "om_audio" {
		t.Fatal("transcript must reply to the audio message without forwarding the quote")
	}
	assertFeishuDeliveryTarget(t, prompt.Context, image.Context)
}

func TestFeishuIdleCommandReceiptsStayInThread(t *testing.T) {
	al, b := newThreadTestLoop(t, `{"reply_in_thread":true}`, &configuredStreamingProvider{})
	for _, cmd := range []string{"stop", "status"} {
		msg := feishuDeliveryMessage("office", "om_"+cmd, "topic_"+cmd)
		msg.Content = "/" + cmd
		al.processMessageSync(t.Context(), msg)
		if reply := expectThreadReply(t, b, msg); reply == "chat response" {
			t.Fatalf("%s unexpectedly reached the model", msg.Content)
		}
	}
}

func TestFeishuQueueAndStopReceiptsStayInThread(t *testing.T) {
	al, b := newThreadTestLoop(t, `{"reply_in_thread":true}`, &configuredStreamingProvider{})
	queued := feishuDeliveryMessage("office", "om_queued", "topic")
	stop := feishuDeliveryMessage("office", "om_stop", "topic")
	stop.Content = "/stop"
	target, err := al.resolveMessageTarget(queued)
	if err != nil {
		t.Fatal(err)
	}
	al.activeTurnStates.Store(
		target.sessionKey,
		&turnState{turnID: makePendingTurnID(target.sessionKey, 1), phase: TurnPhaseSetup},
	)
	runThreadTestLoop(t, al)
	for _, msg := range []bus.InboundMessage{queued, stop} {
		if err := b.PublishInbound(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
		if reply := expectThreadReply(t, b, msg); reply == "chat response" {
			t.Fatal("expected busy receipt, got model reply")
		}
	}
}

type failFirstThreadProvider struct {
	configuredStreamingProvider
	failed bool
}

func (p *failFirstThreadProvider) Chat(
	ctx context.Context,
	messages []providers.Message,
	tools []providers.ToolDefinition,
	model string,
	opts map[string]any,
) (*providers.LLMResponse, error) {
	if !p.failed {
		p.failed = true
		return nil, ErrMemoryEgressDenied
	}
	return p.configuredStreamingProvider.Chat(ctx, messages, tools, model, opts)
}

func TestPendingStopKeepsLegacySteeringErrorDestination(t *testing.T) {
	cfg := newConfiguredStreamingTestConfig(t, false, false, nil)
	b := bus.NewMessageBus()
	al := NewAgentLoop(cfg, b, &failFirstThreadProvider{})
	t.Cleanup(al.Close)
	al.SetSteeringMode(SteeringOneAtATime)
	msg := testInboundMessage(bus.InboundMessage{
		Channel: "test", ChatID: "direct-chat", SenderID: "user", Content: "stopped",
		Context: bus.InboundContext{Channel: "test", ChatID: "direct-chat", ChatType: "direct", SenderID: "user"},
	})
	target, err := al.resolveMessageTarget(msg)
	if err != nil {
		t.Fatal(err)
	}
	al.markPendingStop(target.sessionKey)
	for _, text := range []string{"first follow-up", "second follow-up"} {
		if err := al.enqueueSteeringMessage(
			target.sessionKey,
			target.agent.ID,
			providers.Message{Role: "user", Content: text},
		); err != nil {
			t.Fatal(err)
		}
	}
	runThreadTestLoop(t, al)
	if err := b.PublishInbound(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{ErrMemoryEgressDenied.Error(), "chat response"} {
		select {
		case out := <-b.OutboundChan():
			if out.Channel != msg.Channel || out.ChatID != msg.ChatID || !strings.Contains(out.Content, want) {
				t.Fatalf("unexpected follow-up reply: %+v", out)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing follow-up %q", want)
		}
	}
}

func TestFeishuContinuationDrainsAfterFailedOrEmptyBatch(t *testing.T) {
	for _, empty := range []bool{false, true} {
		name := "failure after pending stop"
		var provider providers.LLMProvider = &failFirstThreadProvider{}
		if empty {
			name = "aborted batch without answer"
			provider = &configuredStreamingProvider{}
		}
		t.Run(name, func(t *testing.T) {
			al, b := newThreadTestLoop(t, `{"reply_in_thread":true}`, provider)
			first := feishuDeliveryMessage("office", "om_original", "topic_a")
			middle := feishuDeliveryMessage("office", "om_middle", "topic_b")
			last := feishuDeliveryMessage("office", "om_last", "topic_c")
			target, err := al.resolveMessageTarget(first)
			if err != nil {
				t.Fatal(err)
			}
			al.markPendingStop(target.sessionKey)
			for _, msg := range []bus.InboundMessage{middle, last} {
				if err := al.enqueueSteeringMessageWithContext(target.sessionKey, target.agent.ID,
					providers.Message{Role: "user", Content: msg.Content}, &msg.Context); err != nil {
					t.Fatal(err)
				}
			}
			if empty {
				// The first continuation consumes the stop in runTurn, returning an empty result.
				al.drainQueuedSteeringContinuations(t.Context(), target, first, &turnDelivery{}, "")
			} else {
				// The worker consumes the stop before it ever starts the original message.
				runThreadTestLoop(t, al)
				if err := b.PublishInbound(t.Context(), first); err != nil {
					t.Fatal(err)
				}
				if reply := expectThreadReply(t, b, middle); !strings.Contains(reply, ErrMemoryEgressDenied.Error()) {
					t.Fatalf("missing failure notice: %q", reply)
				}
			}
			if reply := expectThreadReply(t, b, last); reply != "chat response" {
				t.Fatalf("last reply: %q", reply)
			}
		})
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
	cfg.Channels["office"] = &config.Channel{
		Type: config.ChannelFeishu, Enabled: true,
		Settings: config.RawNode(`{"auto_topic_on_mention":true}`),
	}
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
